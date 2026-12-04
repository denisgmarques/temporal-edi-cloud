# Entry points of the lab. Each target delegates to a script of the same name.
.PHONY: test build up panel destroy check secrets

# Offline test suite: never touches AWS.
test:
	bash scripts/test.sh

# Build the deployable artifacts into dist/.
build:
	bash scripts/build.sh

# Provision the infrastructure and deploy the applications (creates AWS resources).
up:
	bash scripts/up.sh

# Open the panel and the Temporal Web UI through SSM port forwarding.
panel:
	bash scripts/panel.sh

# Remove the lab resources.
destroy:
	bash scripts/destroy.sh

# Report leftover lab resources.
check:
	bash scripts/check.sh

# Scan the content and the git history for secrets.
secrets:
	bash scripts/secrets.sh
