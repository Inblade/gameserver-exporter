IMAGE ?= ghcr.io/inblade/gameserver-exporter:dev

.PHONY: build test vet tidy docker run clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/gameserver-exporter .

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

tidy:
	go mod tidy

docker:
	docker build -t $(IMAGE) .

run: build ## Run locally, then probe with:  curl 'localhost:9116/probe?target=HOST:PORT&module=minecraft-slp'
	./bin/gameserver-exporter

clean:
	rm -rf bin
