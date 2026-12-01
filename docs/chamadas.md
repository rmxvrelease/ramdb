# Fluxo de Chamadas

Esta página mostra quais funções são chamadas, e em que ordem, nos principais caminhos do RamDB. Os detalhes de cada função estão na [Referência de Funções](referencia/server.md).

## Inicialização do servidor

```mermaid
flowchart TD
    main["main<br/>(cmd/ramdb)"] --> run["run_server"]
    run --> newEngine["newEngine(-engine)"]
    newEngine --> lsm["db.NewInMemEngine"]
    newEngine --> pure["db.NewPureMemEngine"]
    newEngine --> sqlite["db.NewInDiskEngine"]
    lsm --> load["loadSSTables"]
    lsm -. "go" .-> flushW["flushWorker"]
    lsm -. "go" .-> compW["compactionWorker"]
    run --> newAOF["aof.NewAOF"]
    newAOF -. "go" .-> aofW["(*AOF).worker"]
    run --> hNew["handler.New"]
    run --> bNew["benchmarks.NewBenchmarkService"]
    run -. "go" .-> bRun["(*BenchmarkService).Run"]
    run --> start["(*Server).StartServing"]
    start --> pool["initializeConnectionPool"]
    pool -. "go × workers" .-> hc["handleConnection"]
```

Linhas tracejadas indicam funções iniciadas como goroutines.

## Atendimento de uma requisição

```mermaid
sequenceDiagram
    autonumber
    participant C as client.Client
    participant S as server
    participant H as handler.CommandHandler
    participant E as db.DBEngine
    participant A as aof.AOF
    participant B as benchmarks

    C->>C: send() monta o quadro (padding, tamanho, id)
    C->>S: roundTrip() escreve na conexão TCP
    S->>S: handleConnection → parseRequest → gotoMessageStart
    S->>H: RequestHandleCallback = Handle(Request)
    alt SET
        H->>E: Put(chave, valor)
        H->>A: Append(payload)
    else GET
        H->>E: Get(chave)
    else DEL
        H->>E: Delete(chave)
        H->>A: Append(payload)
    end
    H-->>S: ByteResponse
    S->>S: encodeResponse → frameResponse
    S-->>C: resposta com o mesmo id
    S->>B: ReportRequest(corpo, recebido, respondido)
    C->>C: readFrame confere o id e trata "ERRO: "
```

Se a conexão reaproveitada pelo cliente tiver sido fechada pelo servidor (por exemplo, depois dos 3 s sem atividade), `roundTrip` falha com um erro marcado como *retryable* e `send` tenta de novo uma única vez numa conexão nova.

## Motor `lsm` (InMemEngine)

### Escrita: `Put` e `Delete`

```mermaid
flowchart TD
    put["(*InMemEngine).Put"] --> rbPut["(*RBTree).Put"]
    del["(*InMemEngine).Delete"] --> rbTomb["(*RBTree).PutTombstone"]
    rbPut --> internal["putInternal → insertFixup<br/>(leftRotate / rightRotate)"]
    rbTomb --> internal
    put --> check{"Len() ≥ MemTableLimit?"}
    del --> check
    check -- sim --> rotate["maybeRotateMemTable"]
    rotate -- "envia ao flushCh" --> flush["flushWorker"]
    flush --> inorder["(*RBTree).GetAllInOrder"]
    flush --> bloom["NewBloomFilter + (*BloomFilter).Add"]
    flush --> write["WriteSSTable"]
```

### Leitura: `Get`

```mermaid
flowchart TD
    get["(*InMemEngine).Get"] --> active["(*RBTree).Get<br/>MemTable ativa"]
    active -- "não achou" --> imm["(*RBTree).Get<br/>imutáveis, da mais nova para a mais antiga"]
    imm -- "não achou" --> might["(*BloomFilter).MightContain<br/>para cada SSTable, da mais nova para a mais antiga"]
    might -- "talvez" --> find["FindInSSTable"]
    find --> footer["readFooter → readIndex → readAtFull"]
    footer --> each["forEachPair no bloco"]
    active -- "achou ou tombstone" --> fim(["resultado"])
    imm -- "achou ou tombstone" --> fim
    find -- "achou ou tombstone" --> fim
```

### Compactação

```mermaid
flowchart TD
    comp["compactionWorker<br/>(a cada 100 ms, se houver ≥ 3 SSTables)"] --> readAll["ReadAllFromSSTable<br/>para cada arquivo"]
    readAll --> data["readSSTableDataSection → forEachPair"]
    comp --> write["WriteSSTable<br/>(arquivo compactado)"]
    comp --> bloom["NewBloomFilter + Add"]
    comp --> entry["newSSTableEntry"]
    comp --> rel["markDeletedAndRelease<br/>nos arquivos antigos"]
    rel --> remove["release → os.Remove<br/>quando nenhuma leitura usa mais o arquivo"]
```

## Motor `pure` (PureMemEngine)

```mermaid
flowchart LR
    put["(*PureMemEngine).Put"] --> clone["cloneBytes"] --> hput["(*HAMT).Put → putHashed → shard → (*hamtNode).put"]
    get["(*PureMemEngine).Get"] --> hget["(*HAMT).Get → getHashed → shard"] --> clone2["cloneBytes"]
    del["(*PureMemEngine).Delete"] --> hdel["(*HAMT).Delete → deleteHashed → shard → (*hamtNode).delete"]
```

## Persistência e métricas

```mermaid
flowchart LR
    handle["(*CommandHandler).Handle"] --> append["(*AOF).Append"] -- "canal" --> worker["(*AOF).worker"] --> file[("database.aof")]
    hc["handleConnection"] --> report["(*BenchmarkClient).ReportRequest"] -- "canal" --> run["(*BenchmarkService).Run"] --> log[("benchmark.log")]
    log --> top["ramdb-top"]
```
