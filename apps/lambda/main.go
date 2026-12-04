// Command lambda is the router Lambda that turns S3 notifications into Temporal calls.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/store"
)

// dialTimeout limits the connection check of a new Temporal client. The deadline
// of the message being handled applies too.
const dialTimeout = 5 * time.Second

func main() {
	objects, err := store.NewS3(context.Background(), os.Getenv(contract.EnvBucket))
	if err != nil {
		log.Fatalf("router: %v", err)
	}
	address := os.Getenv(contract.EnvTemporalAddress)
	if address == "" {
		log.Fatalf("router: %s is not set", contract.EnvTemporalAddress)
	}
	router := NewRouter(objects, newTemporalClient(func(ctx context.Context) (client.Client, error) {
		return client.DialContext(ctx, client.Options{
			HostPort:          address,
			Namespace:         contract.Namespace,
			ConnectionOptions: client.ConnectionOptions{GetSystemInfoTimeout: dialTimeout},
		})
	}))
	lambda.Start(router.Handle)
}

// temporalClient implements Temporal with the SDK client. The client is created
// on first use and kept while the Lambda environment lives; a failed attempt is
// not remembered.
type temporalClient struct {
	dial func(context.Context) (client.Client, error)

	mu     sync.Mutex
	client client.Client
}

var _ Temporal = (*temporalClient)(nil)

func newTemporalClient(dial func(context.Context) (client.Client, error)) *temporalClient {
	return &temporalClient{dial: dial}
}

func (t *temporalClient) connect(ctx context.Context) (client.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client == nil {
		connected, err := t.dial(ctx)
		if err != nil {
			return nil, fmt.Errorf("connect to Temporal: %w", err)
		}
		t.client = connected
	}
	return t.client, nil
}

func (t *temporalClient) StartSupplier(ctx context.Context, input contract.SupplierStart, contentSHA256 string) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	// The workflow is implemented in Java: only its type name and the JSON input
	// cross the language border.
	_, err = c.ExecuteWorkflow(ctx, supplierStartOptions(input.OrderNumber, contentSHA256), contract.SupplierWorkflowType, input)
	if _, started := errors.AsType[*serviceerror.WorkflowExecutionAlreadyStarted](err); started {
		return errAlreadyStarted
	}
	return err
}

func (t *temporalClient) SupplierContentSHA256(ctx context.Context, orderNumber string) (string, error) {
	c, err := t.connect(ctx)
	if err != nil {
		return "", err
	}
	description, err := c.DescribeWorkflowExecution(ctx, contract.SupplierWorkflowID(orderNumber), "")
	if err != nil {
		return "", err
	}
	payload, found := description.GetWorkflowExecutionInfo().GetMemo().GetFields()[contract.ContentSHA256MemoKey]
	if !found {
		// Not started by this router, so it matches no file.
		return "", nil
	}
	var hash string
	if err := converter.GetDefaultDataConverter().FromPayload(payload, &hash); err != nil {
		return "", fmt.Errorf("decode the memo: %w", err)
	}
	return hash, nil
}

func (t *temporalClient) RetailerState(ctx context.Context, orderNumber string) (workflowState, error) {
	c, err := t.connect(ctx)
	if err != nil {
		return 0, err
	}
	description, err := c.DescribeWorkflowExecution(ctx, contract.RetailerWorkflowID(orderNumber), "")
	if err != nil {
		return 0, notFound(err)
	}
	if description.GetWorkflowExecutionInfo().GetStatus() == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
		return workflowRunning, nil
	}
	return workflowClosed, nil
}

func (t *temporalClient) SignalRetailer(ctx context.Context, orderNumber string, signal contract.Ack855Signal) error {
	c, err := t.connect(ctx)
	if err != nil {
		return err
	}
	return notFound(c.SignalWorkflow(ctx, contract.RetailerWorkflowID(orderNumber), "", contract.Ack855SignalName, signal))
}

func (t *temporalClient) RetailerResult(ctx context.Context, orderNumber string) (contract.RetailerResult, error) {
	var result contract.RetailerResult
	c, err := t.connect(ctx)
	if err != nil {
		return result, err
	}
	err = c.GetWorkflow(ctx, contract.RetailerWorkflowID(orderNumber), "").Get(ctx, &result)
	if _, unsuccessful := errors.AsType[*temporal.WorkflowExecutionError](err); unsuccessful {
		return result, fmt.Errorf("%w: %w", errNoResult, err)
	}
	return result, err
}

// notFound translates the "no such workflow" error of the server.
func notFound(err error) error {
	if _, missing := errors.AsType[*serviceerror.NotFound](err); missing {
		return fmt.Errorf("%w: %w", errWorkflowNotFound, err)
	}
	return err
}
