.PHONY: build test install image app clean

build:
	go build -trimpath -ldflags="-s -w" -o ./bin/nai ./cmd/nai

test:
	go vet ./...
	go test -v ./...

install: build
	mkdir -p $(HOME)/.local/bin
	cp ./bin/nai $(HOME)/.local/bin/nai

image: build
	./bin/nai build --dir .

app: install
	bash ./macos/build-app.sh

clean:
	rm -rf ./bin ./.build ./dist
