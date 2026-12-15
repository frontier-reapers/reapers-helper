.PHONY: test vet build-linux clean

test:
	go test -race -count=1 ./...

vet:
	go vet ./...

build-linux:
	mkdir -p dist
	go build -tags "desktop,production,webkit2_41" -ldflags "-s -w" -o dist/reapers-helper .

clean:
	rm -rf dist build/bin
