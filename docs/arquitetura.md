# Arquitetura

O RamDB é um banco chave-valor acessado por TCP. Um único processo (`cmd/ramdb`) recebe as conexões, interpreta os comandos `SET`, `GET` e `DEL` e os aplica a um dos três motores de armazenamento disponíveis. Cada escrita também é registrada em um arquivo de log (AOF).

## Visão em camadas

```mermaid
flowchart TB
    subgraph Clientes
        CLI["ramdb-cli<br/>(cliente interativo)"]
        SPAM["ramdb-spam<br/>(gerador de carga)"]
        LIB["pacote client"]
    end

    subgraph Servidor["Processo ramdb"]
        SRV["server<br/>TCP, framing, pool de conexões"]
        H["handler<br/>SET / GET / DEL"]
        ENG{{"db.DBEngine"}}
        AOF["aof<br/>log append-only"]
        BENCH["benchmarks<br/>métricas por requisição"]
    end

    subgraph Motores
        LSM["InMemEngine (lsm)<br/>RBTree + SSTables + Bloom"]
        PURE["PureMemEngine (pure)<br/>HAMT em memória"]
        SQL["InDiskEngine (sqlite)<br/>SQLite via cgo"]
    end

    TOP["ramdb-top<br/>(monitor)"]

    CLI --> LIB
    SPAM --> LIB
    LIB -- "TCP" --> SRV
    SRV --> H
    SRV --> BENCH
    H --> ENG
    H --> AOF
    ENG --> LSM
    ENG --> PURE
    ENG --> SQL
    AOF --> F1[("database.aof")]
    LSM --> F2[("sstable_*.data")]
    SQL --> F3[("database.sqlite")]
    BENCH --> F4[("benchmark.log")]
    F4 --> TOP
```

## Pacotes

| Pacote | Responsabilidade |
| --- | --- |
| `cmd/ramdb` | Ponto de entrada do servidor: lê as flags, cria o motor, o AOF, o handler e o serviço de métricas, e inicia o `server.Server`. |
| `server` | Escuta em TCP, mantém um pool fixo de goroutines (`-workers`), decodifica as mensagens do protocolo e escreve as respostas. |
| `handler` | Interpreta o corpo da mensagem (`SET <chave> <valor>`, `GET <chave>`, `DEL <chave>`), chama o motor e registra as escritas no AOF. |
| `db` | Interface `DBEngine` e seus três motores, além das estruturas de dados que eles usam (Árvore Rubro-Negra, HAMT, SSTable, Bloom filter). |
| `aof` | Log append-only: as escritas vão por um canal para uma goroutine que grava em `database.aof` e faz `fsync` a cada segundo. |
| `benchmarks` | Recebe um relatório por requisição atendida e grava em `benchmark.log` as linhas `REQ`, `SEC_AVG` e `DROPPED`. |
| `client` | Biblioteca de cliente: monta as mensagens, reaproveita a conexão e tenta de novo uma vez se uma conexão reaproveitada tiver caído. |
| `cmd/ramdb-cli` | Cliente interativo de linha de comando. |
| `cmd/ramdb-spam` | Gerador de carga com proporção configurável de `SET`/`GET`/`DEL`. |
| `cmd/ramdb-top` | Lê `benchmark.log` e mostra vazão e latência em tempo real. |
| `constants` | Constantes compartilhadas do protocolo (byte `SOH` = `0x1`). |
| `utils/buffered_reader` | Leitor com buffer usado pelo servidor para consumir o fluxo TCP. |
| `utils/queue` | Fila FIFO genérica sobre buffer circular. |

## Protocolo

Requisições e respostas usam o mesmo formato de quadro, com cabeçalho de 12 bytes:

| Bytes | Campo | Conteúdo |
| --- | --- | --- |
| `[0:4]` | Padding | `0x01 0x01 0x01 0x01`, marca o início da mensagem |
| `[4:8]` | Tamanho | Tamanho do corpo, `uint32` little endian |
| `[8:12]` | Id | Id da requisição, `uint32` little endian; a resposta repete o mesmo id |
| `[12:]` | Corpo | Texto do comando ou da resposta |

- Respostas de sucesso trazem `OK` (para `SET`/`DEL`) ou o valor lido (para `GET`).
- Respostas de erro começam com `ERRO: `.
- Se todos os workers estiverem ocupados, o servidor responde `full` com id `0` e fecha a conexão. Por isso o cliente nunca usa o id `0`.
- O servidor rejeita corpos maiores que `MessageMaxSize` (4096 bytes) e fecha conexões que ficam 3 segundos sem enviar nada.

## Modelo de concorrência do servidor

`StartServing` cria `MaxConnections` goroutines que leem de um canal sem buffer. O laço de `Accept` tenta entregar cada conexão nova a esse canal; se nenhuma goroutine estiver livre, a conexão é recusada com `full`. Cada goroutine atende uma conexão por vez até ela fechar ou passar o tempo limite de leitura, e então volta a esperar a próxima.

## Motores de armazenamento

O motor é escolhido pela flag `-engine` e todos implementam `db.DBEngine` (`Put`, `Get`, `Delete`).

### `lsm`: InMemEngine (padrão)

Uma árvore LSM simplificada:

```mermaid
flowchart LR
    W["Put / Delete"] --> A["MemTable ativa<br/>(RBTree)"]
    A -- "atingiu MemTableLimit" --> I["MemTables imutáveis<br/>(até 4)"]
    I -- "flushWorker" --> S["SSTables em disco<br/>+ Bloom filter em memória"]
    S -- "compactionWorker<br/>(≥ 3 arquivos)" --> C["1 SSTable compactada"]
```

- **Escrita:** vai para a MemTable ativa, uma Árvore Rubro-Negra. `Delete` grava uma *tombstone* em vez de remover. Quando a árvore atinge `MemTableLimit` entradas, ela vira imutável, uma nova árvore ativa é criada e a antiga é enviada ao `flushWorker`. Se já houver 4 imutáveis esperando, a escrita espera o disco liberar espaço.
- **Flush:** o `flushWorker` grava a árvore imutável, em ordem, em `sstable_<timestamp>.data` e cria um Bloom filter com as chaves do arquivo.
- **Leitura:** procura da camada mais nova para a mais antiga: MemTable ativa, imutáveis e depois as SSTables. O Bloom filter de cada SSTable evita abrir arquivos que certamente não têm a chave. Encontrar uma tombstone encerra a busca com "chave não encontrada".
- **Compactação:** a cada 100 ms, se houver 3 ou mais SSTables, o `compactionWorker` junta todas em um único arquivo, mantendo a versão mais nova de cada chave e descartando as tombstones. Os arquivos antigos são apagados quando nenhuma leitura em andamento os usa mais (contagem de referências em `ssTable`).
- **Reinício:** `NewInMemEngine` recarrega os `sstable_*.data` existentes e reconstrói os Bloom filters.

**Formato do arquivo SSTable:**

```
[registros][índice][rodapé]

registro: [tombstone: 1 byte][tamChave: u32][chave][tamValor: u32][valor]
índice:   [qtd: u32] e, para cada entrada (1 a cada 32 registros), [tamChave: u32][chave][offset: i64]
rodapé:   [offsetDoÍndice: i64][magic "RAMD": u32]
```

Para buscar uma chave, `FindInSSTable` lê o rodapé e o índice, encontra por busca binária o bloco de até 32 registros que pode conter a chave e lê só esse bloco.

### `pure`: PureMemEngine

Mantém tudo em memória numa HAMT (*Hash Array Mapped Trie*) dividida em 32 shards, cada um com seu próprio lock. Não grava nada em disco e copia chaves e valores na entrada e na saída.

### `sqlite`: InDiskEngine

Guarda os pares numa tabela `kv` de um arquivo SQLite (`database.sqlite`) em modo WAL. Exige CGO e um compilador C, porque usa `github.com/mattn/go-sqlite3`.

## Persistência (AOF)

Todo `SET` e `DEL` bem-sucedido é passado ao `aof.AOF`, que coloca o comando num canal de 1024 posições. Uma goroutine grava cada comando, seguido de `\n`, em `database.aof` e chama `Sync` a cada segundo e ao fechar.

!!! note
    Hoje o arquivo AOF só é escrito: o servidor não o relê ao iniciar. Com o motor `lsm`, os dados que já foram para SSTables sobrevivem a um reinício, mas o conteúdo das MemTables ainda não gravadas se perde.

## Métricas

Depois de responder cada requisição, o servidor chama `BenchmarkClient.ReportRequest` com o horário de recebimento e de resposta. O envio ao `BenchmarkService` não bloqueia: se o canal estiver cheio, o relatório é descartado e contado. O serviço grava em `benchmark.log`:

- `REQ | recebido_µs | respondido_µs | latência_µs | COMANDO`
- `SEC_AVG | segundo | requisições | latência_média_µs`
- `DROPPED | segundo | relatórios_descartados`

O `ramdb-top` lê esse arquivo e mostra os números em tempo real.
