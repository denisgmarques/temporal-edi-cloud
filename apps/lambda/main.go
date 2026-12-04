// Command lambda is the router Lambda that turns S3 notifications into Temporal calls.
// This is the skeleton: it only pins the libraries the router is built on.
package main

import (
	"log"

	_ "github.com/aws/aws-lambda-go/events"
	_ "github.com/aws/aws-lambda-go/lambda"
	_ "github.com/aws/aws-sdk-go-v2/config"
	_ "github.com/aws/aws-sdk-go-v2/service/s3"
	_ "go.temporal.io/api/serviceerror"
	_ "go.temporal.io/sdk/client"
)

func main() {
	log.Println("router lambda skeleton")
}
