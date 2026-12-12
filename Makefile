BIN_DIR := bin
LDFLAGS := -s -w

.PHONY: all build gui fmt release openwrt clean

all: fmt build

build:
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/s5ts ./cmd/s5ts
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/s5tc ./cmd/s5tc

gui:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags "$(LDFLAGS) -H=windowsgui" -o $(BIN_DIR)/s5tc-gui.exe ./cmd/s5tc-gui

fmt:
	go fmt ./...

release:
	bash ./package.sh

openwrt:
	mkdir -p packages $(BIN_DIR)/openwrt
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/openwrt/s5tc-amd64 ./cmd/s5tc
	sh ./gateway/openwrt/luci-lua/pack-ipk.sh --arch x86_64 --bin $(BIN_DIR)/openwrt/s5tc-amd64 --out-dir packages
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/openwrt/s5tc-arm64 ./cmd/s5tc
	sh ./gateway/openwrt/luci-lua/pack-ipk.sh --arch aarch64_generic --bin $(BIN_DIR)/openwrt/s5tc-arm64 --out-dir packages
	CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/openwrt/s5tc-mipsle ./cmd/s5tc
	sh ./gateway/openwrt/luci-lua/pack-ipk.sh --arch mipsel_24kc --bin $(BIN_DIR)/openwrt/s5tc-mipsle --out-dir packages
	rm -rf $(BIN_DIR)/openwrt

clean:
	rm -rf $(BIN_DIR) packages
