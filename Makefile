.PHONY: run test test-integration

run:
	go run ./cmd/edge-demo --config ./edge.yaml

test:
	go test ./...

test-integration:
	go test -tags=integration ./...
