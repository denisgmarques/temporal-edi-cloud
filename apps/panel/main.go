// Command panel serves the single-page web panel of the lab.
// This is the skeleton: it only pins the libraries the panel is built on.
package main

import (
	"log"

	_ "github.com/aws/aws-sdk-go-v2/config"
	_ "github.com/aws/aws-sdk-go-v2/service/s3"
	_ "github.com/aws/aws-sdk-go-v2/service/sqs"
	_ "go.temporal.io/api/serviceerror"
	_ "go.temporal.io/sdk/client"
)

func main() {
	log.Println("panel skeleton")
}
