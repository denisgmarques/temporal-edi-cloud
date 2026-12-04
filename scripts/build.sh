#!/usr/bin/env bash
# Builds the deployable artifacts on the developer machine (`make build`):
#
#   dist/bundle.tar.gz  what the EC2 instance downloads at first boot
#   dist/lambda.zip     the router Lambda
#
# Nothing is compiled on the instance. The build is deterministic: an unchanged
# tree gives identical files, so Terraform does not replace the instance.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
source scripts/lib.sh

for tool in go mvn java tar gzip zip; do
  require_tool "$tool"
done

# Fixed timestamp of every file inside the archives.
STAMP='2026-01-01T00:00:00Z'

# Extra options from the environment would change the output.
unset GOFLAGS GZIP ZIPOPT TAR_OPTIONS

stage=dist/stage
rm -rf "$stage"
mkdir -p "$stage/bundle/bin" "$stage/lambda"

go_build() {
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 \
    go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' "$@"
}

echo "Building the Go applications"
go_build -o "$stage/bundle/bin/retailer" ./apps/retailer
go_build -o "$stage/bundle/bin/panel" ./apps/panel
# The "provided" Lambda runtimes start a program named bootstrap.
go_build -tags lambda.norpc -o "$stage/lambda/bootstrap" ./apps/lambda

echo "Building the supplier (Java)"
mvn -B -q -f apps/supplier/pom.xml clean package -DskipTests
cp apps/supplier/target/supplier.jar "$stage/bundle/supplier.jar"
cp deploy/compose.yaml "$stage/bundle/compose.yaml"

echo "Packing dist/bundle.tar.gz"
# Sorted names, fixed times, owners and modes; gzip -n leaves out name and time.
LC_ALL=C tar --format=gnu --sort=name --mtime="$STAMP" --owner=0 --group=0 --numeric-owner \
  --mode='u=rwX,go=rX' -C "$stage/bundle" -cf - bin compose.yaml supplier.jar |
  gzip -n -9 >"$stage/bundle.tar.gz"

echo "Packing dist/lambda.zip"
chmod 755 "$stage/lambda/bootstrap"
TZ=UTC touch -d "$STAMP" "$stage/lambda/bootstrap"
# -X leaves out owner and extended timestamps.
(cd "$stage/lambda" && TZ=UTC zip -q -X ../lambda.zip bootstrap)

mv "$stage/bundle.tar.gz" dist/bundle.tar.gz
mv "$stage/lambda.zip" dist/lambda.zip
rm -rf "$stage"

echo "Built:"
sha256sum dist/bundle.tar.gz dist/lambda.zip
