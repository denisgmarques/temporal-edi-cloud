// Command panel serves the single-page web panel of the lab.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/store"
)

const (
	// listenAddress is inside the container; Compose publishes it on the
	// loopback interface of the instance only.
	listenAddress = ":8080"

	defaultRefreshSeconds = 3
	defaultTemporalUIURL  = "http://localhost:8233"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("panel: %v", err)
	}
}

// configFromEnv reads the configuration, applying the defaults to unset
// variables.
func configFromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		InstanceID:     getenv(contract.EnvInstanceID),
		RefreshSeconds: defaultRefreshSeconds,
		TemporalUIURL:  defaultTemporalUIURL,
	}
	if cfg.InstanceID == "" {
		return Config{}, fmt.Errorf("%s is not set", contract.EnvInstanceID)
	}
	if text := getenv(contract.EnvPanelRefreshSeconds); text != "" {
		seconds, err := strconv.ParseInt(text, 10, 32)
		if err != nil || seconds <= 0 {
			return Config{}, fmt.Errorf("%s must be a positive number of seconds, got %q", contract.EnvPanelRefreshSeconds, text)
		}
		cfg.RefreshSeconds = int(seconds)
	}
	if text := getenv(contract.EnvTemporalUIURL); text != "" {
		cfg.TemporalUIURL = text
	}
	return cfg, nil
}

func run() error {
	cfg, err := configFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	queueURL := os.Getenv(contract.EnvDeadLetterQueueURL)
	if queueURL == "" {
		return fmt.Errorf("%s is not set", contract.EnvDeadLetterQueueURL)
	}
	ctx := context.Background()
	objects, err := store.NewS3(ctx, os.Getenv(contract.EnvBucket))
	if err != nil {
		return err
	}
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load the AWS configuration: %w", err)
	}
	// An empty address means the SDK default, localhost:7233.
	sdkClient, err := client.Dial(client.Options{
		HostPort:  os.Getenv(contract.EnvTemporalAddress),
		Namespace: contract.Namespace,
	})
	if err != nil {
		return fmt.Errorf("connect to Temporal: %w", err)
	}
	defer sdkClient.Close()

	queue := &sqsQueue{client: sqs.NewFromConfig(awsConfig), url: queueURL}
	go NewWatcher(queue, objects, cfg.InstanceID, time.Duration(cfg.RefreshSeconds)*time.Second).Run(ctx)

	server := &http.Server{
		Addr:              listenAddress,
		Handler:           NewServer(cfg, objects, &temporalClient{client: sdkClient}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("panel listening on %s", listenAddress)
	return server.ListenAndServe()
}

// temporalClient implements Temporal with the SDK client.
type temporalClient struct {
	client client.Client
}

var _ Temporal = (*temporalClient)(nil)

// StartRetailer starts a process instance, with the order number as its business
// key.
func (t *temporalClient) StartRetailer(ctx context.Context, order contract.RetailerStart) error {
	_, err := t.client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                                       contract.RetailerWorkflowID(order.OrderNumber),
		TaskQueue:                                contract.RetailerTaskQueue,
		WorkflowIDReusePolicy:                    enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
		WorkflowExecutionErrorWhenAlreadyStarted: true,
	}, contract.RetailerWorkflowType, order)
	return err
}

// SignalDecision answers the waiting supplier workflow, much like completing a
// user task.
func (t *temporalClient) SignalDecision(ctx context.Context, orderNumber string, decision contract.SupplierDecision) error {
	err := t.client.SignalWorkflow(ctx, contract.SupplierWorkflowID(orderNumber), "", contract.DecisionSignalName, decision)
	if _, missing := errors.AsType[*serviceerror.NotFound](err); missing {
		return fmt.Errorf("%w: %w", errWorkflowNotFound, err)
	}
	return err
}
