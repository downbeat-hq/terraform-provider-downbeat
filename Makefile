.PHONY: build test testacc lint docs api

build:
	go build -o terraform-provider-downbeat .

test:  ## unit tests, no server needed
	go test -race -count=1 ./...

# Acceptance tests make real objects: point them at a local or test portal
# with an admin key, never at production.
#   DOWNBEAT_BASE_URL=http://localhost:8080 DOWNBEAT_API_KEY=dbk_... make testacc
# Run them with OpenTofu instead of Terraform:
#   TF_ACC_TERRAFORM_PATH=$(which tofu) TF_ACC_PROVIDER_HOST=registry.opentofu.org make testacc
testacc:
	TF_ACC=1 go test -count=1 -v ./internal/provider/

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...

docs:  ## regenerate docs/ from the schema and examples/
	go generate ./...

api:  ## fetch the API's public description again, for parity_test.go
	curl -fsS -o api/openapi.json https://api.downbeat.sh/api/v1/openapi.json
