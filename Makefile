.DEFAULT_GOAL := build
ROOT_DIR := $(shell dirname "$(realpath $(lastword $(MAKEFILE_LIST)))")
include Makefile.defs

OPERATOR_TARGETS := dolphin-operator dolphin-operator-generic dolphin-operator-aws dolphin-operator-azure
TARGETS := $(OPERATOR_TARGETS) node-agent
.PHONY: all build $(TARGETS) clean install install-generic install-aws install-azure docker-operator-image-generic docker-node-agent-image docker-image-generic

all: build

build: dolphin-operator node-agent


IMAGE_REPOSITORY ?= docker.io/jimin1/dolphin-operator-generic
IMAGE_TAG ?= latest
NODE_AGENT_IMAGE_REPOSITORY ?= docker.io/jimin1/dolphin-node-agent
NODE_AGENT_IMAGE_TAG ?= $(IMAGE_TAG)

PLATFORMS ?= linux/amd64,linux/arm64
BPF_ARCH ?= $(shell if [ "$$(uname -m)" = "aarch64" ]; then echo arm64; else echo amd64; fi)

.PHONY: docker-image-multiarch docker-node-agent-image-multiarch
test-node-agent:
	go test ./cmd/node-agent ./agent/nodeagent ./agent/nftables ./agent/ebpf

test-networkpolicy:
	bash operator/pkg/networkpolicy/testdata/standardnp/test-standard-np.sh

test-cluster-networkpolicy:
	bash operator/pkg/networkpolicy/testdata/anp/test-anp-data.sh

test-cnp:
	bash operator/pkg/networkpolicy/testdata/cnp/test-cnp.sh

test-l7:
	bash operator/pkg/networkpolicy/testdata/L7/test-l7.sh http
	bash operator/pkg/networkpolicy/testdata/L7/test-l7.sh dns

test-networkpolicy-all: test-node-agent test-networkpolicy test-cluster-networkpolicy test-cnp test-l7

.PHONY: test-node-agent test-networkpolicy test-cluster-networkpolicy test-cnp test-l7 test-networkpolicy-all

docker-image-multiarch: dolphin-operator-generic
	docker buildx build \
		--platform $(PLATFORMS) \
		-f images/Dockerfile \
		-t $(IMAGE_REPOSITORY):$(IMAGE_TAG) \
		--push .

docker-node-agent-image-multiarch:
	docker buildx build \
		--platform $(PLATFORMS) \
		-f images/Dockerfile.node-agent \
		-t $(NODE_AGENT_IMAGE_REPOSITORY):$(NODE_AGENT_IMAGE_TAG) \
		--push .

# Existing provider variants remain available as explicit targets.
dolphin-operator: GO_TAGS_FLAGS+=ipam_provider_aws,ipam_provider_azure,ipam_provider_operator
dolphin-operator-generic: GO_TAGS_FLAGS+=ipam_provider_operator
dolphin-operator-aws: GO_TAGS_FLAGS+=ipam_provider_aws
dolphin-operator-azure: GO_TAGS_FLAGS+=ipam_provider_azure

$(OPERATOR_TARGETS):
	@echo "Building $@ with GO_TAGS_FLAGS=$(GO_TAGS_FLAGS)"
	go build -race -tags "$(GO_TAGS_FLAGS)" -o $@ .

node-agent:
	@echo "Building CO-RE eBPF object for $(BPF_ARCH)"
	CLANG=clang BPF_ARCH=$(BPF_ARCH) ./agent/ebpf/build.sh build/ebpf
	@echo "Building node-agent (selectable eBPF/nftables backend + proxy manager)"
	CGO_ENABLED=0 go build -o $@ ./cmd/node-agent

docker-operator-image-generic: docker-image-multiarch

docker-node-agent-image: docker-node-agent-image-multiarch

docker-image-generic: docker-image-multiarch

clean:
	rm -f $(TARGETS)
	$(GO) clean $(GOCLEAN)

install: $(TARGETS)
	$(INSTALL) -m 0755 -d $(DESTDIR)$(BINDIR)
	$(foreach target,$(TARGETS), $(INSTALL) -m 0755 $(target) $(DESTDIR)$(BINDIR);)

install-generic: dolphin-operator-generic
	$(INSTALL) -m 0755 -d $(DESTDIR)$(BINDIR)
	$(INSTALL) -m 0755 dolphin-operator-generic $(DESTDIR)$(BINDIR)

install-aws: dolphin-operator-aws
	$(INSTALL) -m 0755 -d $(DESTDIR)$(BINDIR)
	$(INSTALL) -m 0755 dolphin-operator-aws $(DESTDIR)$(BINDIR)

install-azure: dolphin-operator-azure
	$(INSTALL) -m 0755 -d $(DESTDIR)$(BINDIR)
	$(INSTALL) -m 0755 dolphin-operator-azure $(DESTDIR)$(BINDIR)
