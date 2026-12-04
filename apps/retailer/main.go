// Command retailer is the Temporal worker for the retailer side of the lab.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"

	"temporal-edi-cloud/internal/contract"
	"temporal-edi-cloud/internal/store"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("retailer worker: %v", err)
	}
}

func run() error {
	timers, err := TimersFromEnv(os.Getenv)
	if err != nil {
		return err
	}
	instanceID := os.Getenv(contract.EnvInstanceID)
	if instanceID == "" {
		return fmt.Errorf("%s is not set", contract.EnvInstanceID)
	}
	objects, err := store.NewS3(context.Background(), os.Getenv(contract.EnvBucket))
	if err != nil {
		return err
	}
	// An empty address means the SDK default, localhost:7233.
	temporalClient, err := client.Dial(client.Options{
		HostPort:  os.Getenv(contract.EnvTemporalAddress),
		Namespace: contract.Namespace,
	})
	if err != nil {
		return fmt.Errorf("connect to Temporal: %w", err)
	}
	defer temporalClient.Close()

	// A worker polls a task queue, much like a Camunda external task worker.
	// There is no deployment step: the process definition is this program.
	w := worker.New(temporalClient, contract.RetailerTaskQueue, worker.Options{})
	w.RegisterWorkflow(RetailerWorkflow)
	w.RegisterActivity(NewActivities(objects, instanceID, timers))
	return w.Run(worker.InterruptCh())
}
