# Makefile multiplataforma (Linux, macOS, MSYS2/Git Bash e Windows)

ADDR      ?= :8000
PORT      ?=
ENGINE    ?= lsm
BENCH_LOG ?= benchmark.log

# Parâmetros padrão do ramdb-spam (alinhados com spam-server.sh)
SPAM_KEYS ?= 50000
SPAM_C    ?= 50
SPAM_SET  ?= 10
SPAM_GET  ?= 90
SPAM_DEL  ?= 0
SPAM_D    ?= 0

TARGET_ADDR := $(if $(PORT),:$(PORT),$(ADDR))
SERVER_ADDR_FLAG := $(if $(PORT),-port $(PORT),-addr $(ADDR))

.PHONY: all help build run cli top spam fill test test-race bench docs clean

all: build

help: ## Mostra os alvos disponíveis e variáveis configuráveis
	$(info Alvos disponíveis:)
	$(info   make build       Compila os binários (ramdb, ramdb-cli, ramdb-top, ramdb-spam) em ./bin/ (CGO_ENABLED=0))
	$(info   make run         Inicia o servidor ramdb (ENGINE=$(ENGINE), ADDR=$(TARGET_ADDR)))
	$(info   make cli         Inicia o cliente interativo ramdb-cli (ADDR=$(TARGET_ADDR)))
	$(info   make top         Inicia o monitor ramdb-top (BENCH_LOG=$(BENCH_LOG)))
	$(info   make spam        Executa o gerador de carga ramdb-spam (ADDR=$(TARGET_ADDR)))
	$(info   make fill        Popula o banco via ramdb-spam (100% SET por 20s, como fill-database.sh))
	$(info   make test        Executa todos os testes (go test -v ./...))
	$(info   make test-race   Executa os testes com detector de race conditions (go test -race ./...))
	$(info   make bench       Executa os benchmarks em ./db/... e ./benchmarks/...)
	$(info   make docs        Regenera docs/referencia/*.md a partir dos comentários Go (gomarkdoc))
	$(info   make clean       Remove ./bin/, *.aof, *.sst, *.log e sstable_*.data)
	$(info )
	$(info Variáveis configuráveis (ex: make run ENGINE=pure PORT=8001):)
	$(info   ADDR=$(ADDR)  PORT=$(PORT)  ENGINE=$(ENGINE)  BENCH_LOG=$(BENCH_LOG))
	$(info   SPAM_KEYS=$(SPAM_KEYS)  SPAM_C=$(SPAM_C)  SPAM_SET=$(SPAM_SET)  SPAM_GET=$(SPAM_GET)  SPAM_DEL=$(SPAM_DEL)  SPAM_D=$(SPAM_D))
	@cd .

build: export CGO_ENABLED=0
build: ## Compila todos os binários para ./bin/ com CGO_ENABLED=0
	go build -o ./bin/ ./cmd/ramdb ./cmd/ramdb-cli ./cmd/ramdb-top ./cmd/ramdb-spam

run: ## Inicia o servidor ramdb
	go run ./cmd/ramdb $(SERVER_ADDR_FLAG) -engine $(ENGINE) -benchmark-output $(BENCH_LOG)

cli: ## Executa o cliente interativo ramdb-cli
	go run ./cmd/ramdb-cli -addr $(TARGET_ADDR)

top: ## Executa o monitor de métricas ramdb-top
	go run ./cmd/ramdb-top -i $(BENCH_LOG)

spam: ## Executa o gerador de carga ramdb-spam (padrão 90% GET / 10% SET)
	go run ./cmd/ramdb-spam -addr $(TARGET_ADDR) -keys $(SPAM_KEYS) -c $(SPAM_C) -set $(SPAM_SET) -get $(SPAM_GET) -del $(SPAM_DEL) -d $(SPAM_D)

fill: ## Popula o servidor com 100% de SETs por 20s (equivalente ao fill-database.sh)
	go run ./cmd/ramdb-spam -addr $(TARGET_ADDR) -keys $(SPAM_KEYS) -c $(SPAM_C) -set 100 -get 0 -del 0 -d 20s

test: ## Executa a suíte de testes completa
	go test -v ./...

test-race: ## Executa os testes com -race (requer CGO habilitado)
	go test -race ./...

bench: ## Executa os benchmarks de armazenamento, servidor e cliente
	go test -run "^$$" -bench . -benchmem ./db/... ./benchmarks/...

GOMARKDOC ?= go run github.com/princjef/gomarkdoc/cmd/gomarkdoc@latest
GOMARKDOC_FLAGS := -u --repository.url https://github.com/rmxvrelease/ramdb --repository.default-branch master --repository.path /
REF := docs/referencia

docs: ## Regenera a referência da API (docs/referencia) a partir dos comentários Go
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/aof.md ./aof
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/client.md ./client
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/cmd.md ./cmd/...
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/constants.md ./constants
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/db.md ./db
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/handler.md ./handler
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/server.md ./server
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/utils.md ./utils/...
	$(GOMARKDOC) $(GOMARKDOC_FLAGS) -o $(REF)/pacotes.md ./aof ./client ./cmd/... ./constants ./db ./handler ./server ./utils/...
# gomarkdoc escapa "\_" duas vezes em títulos e escapa "~", que o Python-Markdown (MkDocs) não remove
	sed -i.bak -e 's/\\\\\\_/\\_/g' -e 's/\\~/~/g' $(REF)/*.md && rm -f $(REF)/*.md.bak

clean: ## Remove ./bin/, *.aof, *.sst e *.log
ifeq ($(OS),Windows_NT)
	powershell -NoProfile -Command "Remove-Item -Recurse -Force -ErrorAction SilentlyContinue bin; Get-ChildItem -Recurse -File -Include *.aof,*.sst,*.log,sstable_*.data | Remove-Item -Force -ErrorAction SilentlyContinue"
else
	rm -rf ./bin
	find . -path ./.git -prune -o -type f \( -name "*.aof" -o -name "*.sst" -o -name "*.log" -o -name "sstable_*.data" \) -exec rm -f {} +
endif
