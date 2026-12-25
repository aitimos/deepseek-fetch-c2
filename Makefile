BIN := bin/teamserver bin/implant bin/tsctl
LDFLAGS := -s -w

.PHONY: build fmt vet clean

build:
	@mkdir -p bin
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/teamserver ./teamserver
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/implant ./implant
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/tsctl ./tsctl

fmt:
	gofmt -w internal teamserver implant tsctl

vet:
	go vet ./...

clean:
	rm -rf bin
