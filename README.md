# Temporal EDI Cloud Lab

A didactic, cloud-only lab that exchanges X12 850 and 855 documents between a Go
retailer and a Java supplier, orchestrated by Temporal on AWS.

## Layout

| Path | Content |
|------|---------|
| `apps/retailer` | Retailer worker (Go) |
| `apps/supplier` | Supplier worker (Java 25, Maven) |
| `apps/panel` | Web panel (Go, one HTML page) |
| `apps/lambda` | Router Lambda (Go) |
| `infra` | Terraform configuration |
| `scripts` | Scripts behind the `make` targets |

## Tests

```bash
make test
```

The tests run offline: they use no AWS credentials and call no AWS API. The first
run downloads the Go toolchain, the Go and Maven dependencies and the Terraform
provider.
