package db

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrKeyNotFound é devolvido por todos os motores quando a chave não existe ou
// foi removida.
var ErrKeyNotFound = errors.New("chave não encontrada")

// errTombstone é usado internamente pelas camadas da LSM (BWTree e SSTable) para
// avisar que a chave foi removida e que a busca não deve continuar nas camadas
// mais antigas. InMemEngine.Get o converte em ErrKeyNotFound.
var errTombstone = errors.New("internal: tombstone")

// KVPair é a struct usada pelo bwtree.go e sstable.go
type KVPair struct {
	Key       []byte
	Value     []byte
	Tombstone bool
}

const (
	// MemTableLimit é o número de entradas a partir do qual a MemTable ativa vira
	// imutável e é enviada para o disco. maxImmutableTables é quantas MemTables
	// imutáveis podem esperar o flush ao mesmo tempo antes de as escritas pararem.
	MemTableLimit      = 16384
	maxImmutableTables = 4

	// BloomFalsePositiveRate é a chance de o filtro dizer "talvez" para uma chave que
	// não está no arquivo. 1% custa ~9,6 bits por chave (~19,6 KB para 16384 chaves).
	BloomFalsePositiveRate = 0.01
)

// ssTable é uma entrada do catálogo em RAM com contagem de referências para evitar
// que a compactação remova um arquivo enquanto um Get concorrente ainda o lê.
type ssTable struct {
	path    string
	filter  *BloomFilter
	refs    atomic.Int32
	deleted atomic.Bool
}

// newSSTableEntry cria a entrada do catálogo para um arquivo SSTable, já com a
// referência pertencente ao próprio catálogo.
//
// Parâmetros:
//   - path: caminho do arquivo.
//   - filter: Bloom filter com as chaves do arquivo.
//
// Retorno:
//   - *ssTable: entrada com contagem de referências igual a 1.
//
// Fluxo de chamadas:
//   - Chamada por: loadSSTables, (*InMemEngine).flushWorker, (*InMemEngine).compactionWorker
func newSSTableEntry(path string, filter *BloomFilter) *ssTable {
	t := &ssTable{path: path, filter: filter}
	t.refs.Store(1) // referência pertencente ao catálogo e.sstables
	return t
}

// acquire registra uma leitura em andamento, impedindo que o arquivo seja apagado
// até o release correspondente.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Get
func (t *ssTable) acquire() {
	t.refs.Add(1)
}

// release libera uma referência. Se era a última e o arquivo já foi marcado como
// apagado pela compactação, remove o arquivo do disco.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Get, (*ssTable).markDeletedAndRelease
func (t *ssTable) release() {
	if t.refs.Add(-1) == 0 && t.deleted.Load() {
		os.Remove(t.path)
	}
}

// markDeletedAndRelease marca o arquivo para remoção e libera a referência do
// catálogo. O arquivo é apagado assim que a última leitura em andamento terminar.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).compactionWorker
func (t *ssTable) markDeletedAndRelease() {
	t.deleted.Store(true)
	t.release()
}

// InMemEngine controla a MemTable ativa, a fila de MemTables imutáveis e o catálogo de SSTables em disco.
type InMemEngine struct {
	mu             sync.RWMutex
	flushCond      *sync.Cond
	activeTree     *BWTree
	immutableTrees []*BWTree    // da mais antiga para a mais nova
	sstables       []*ssTable   // catálogo do disco, do mais antigo para o mais novo
	flushCh        chan *BWTree // capacidade igual a maxImmutableTables
	diskLookups    atomic.Int64 // quantas vezes o Get precisou abrir um SSTable
}

// NewInMemEngine inicializa o motor de armazenamento LSM-Tree.
func NewInMemEngine() *InMemEngine {
	sstables := loadSSTables()
	e := &InMemEngine{
		activeTree: NewBWTree(),
		sstables:   sstables,
		flushCh:    make(chan *BWTree, maxImmutableTables),
	}
	e.flushCond = sync.NewCond(&e.mu)
	go e.compactionWorker()
	go e.flushWorker()
	return e
}

// loadSSTables encontra os SSTables deixados por execuções anteriores e remonta o
// filtro de Bloom de cada um em RAM.
func loadSSTables() []*ssTable {
	paths, _ := filepath.Glob("sstable_*.data")

	type file struct {
		timestamp int64
		path      string
	}
	var files []file
	for _, path := range paths {
		ts, err := parseSSTableTimestamp(path)
		if err != nil {
			continue
		}
		files = append(files, file{ts, path})
	}

	sort.Slice(files, func(i, j int) bool { return files[i].timestamp < files[j].timestamp })

	var tables []*ssTable
	for _, f := range files {
		keys, err := ReadSSTableKeys(f.path)
		var filter *BloomFilter
		if err != nil {
			fmt.Printf("[Maestro - AVISO] Sem filtro para %s: %v\n", f.path, err)
		} else {
			filter = newFilterFromKeys(keys)
		}
		tables = append(tables, newSSTableEntry(f.path, filter))
	}
	return tables
}

// parseSSTableTimestamp extrai o timestamp em nanossegundos do nome de um arquivo
// sstable_<timestamp>.data.
//
// Parâmetros:
//   - path: caminho do arquivo.
//
// Retorno:
//   - int64: o timestamp.
//   - error: erro se o nome não seguir o padrão.
//
// Fluxo de chamadas:
//   - Chamada por: loadSSTables, (*InMemEngine).compactionWorker
func parseSSTableTimestamp(path string) (int64, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "sstable_"), ".data")
	return strconv.ParseInt(name, 10, 64)
}

// newFilterFromKeys cria um Bloom filter dimensionado para as chaves informadas e
// adiciona todas elas.
//
// Parâmetros:
//   - keys: chaves do arquivo SSTable.
//
// Retorno:
//   - *BloomFilter: filtro com taxa de falsos positivos BloomFalsePositiveRate.
//
// Fluxo de chamadas:
//   - Chamada por: loadSSTables
//   - Chama: NewBloomFilter, (*BloomFilter).Add (bloom.go)
func newFilterFromKeys(keys [][]byte) *BloomFilter {
	filter := NewBloomFilter(len(keys), BloomFalsePositiveRate)
	for _, key := range keys {
		filter.Add(key)
	}
	return filter
}

// flushWorker é a goroutine que grava em disco as MemTables imutáveis recebidas
// por flushCh, uma de cada vez e na ordem em que ficaram cheias.
//
// Para cada árvore: lê os pares em ordem, monta o Bloom filter, grava o arquivo
// sstable_<timestamp>.data, adiciona o arquivo ao catálogo, tira a árvore da
// lista de imutáveis e acorda as escritas que esperavam espaço. Se a gravação
// falhar, a árvore sai da lista mesmo assim e os dados dela se perdem.
//
// Fluxo de chamadas:
//   - Iniciada por: NewInMemEngine
//   - Chama: (*BWTree).GetAllInOrder, NewBloomFilter, WriteSSTable, newSSTableEntry
func (e *InMemEngine) flushWorker() {
	for treeToFlush := range e.flushCh {
		orderedData := treeToFlush.GetAllInOrder()
		filename := fmt.Sprintf("sstable_%d.data", time.Now().UnixNano())

		filter := NewBloomFilter(len(orderedData), BloomFalsePositiveRate)
		for _, kv := range orderedData {
			filter.Add(kv.Key)
		}

		err := WriteSSTable(orderedData, filename)
		if err != nil {
			fmt.Printf("[Worker de Disco - ERRO CRÍTICO] Falha ao salvar %s: %v\n", filename, err)
		}

		e.mu.Lock()
		if err == nil {
			e.sstables = append(e.sstables, newSSTableEntry(filename, filter))
		}
		if len(e.immutableTrees) > 0 && e.immutableTrees[0] == treeToFlush {
			e.immutableTrees = e.immutableTrees[1:]
		}
		e.flushCond.Broadcast()
		e.mu.Unlock()
	}
}

// compactionWorker é a goroutine que, a cada 100 ms, junta todas as SSTables em
// uma só quando há 3 ou mais.
//
// Para cada chave fica só a versão mais nova, e as tombstones são descartadas. O
// arquivo compactado recebe o timestamp do mais novo dos arquivos juntados mais
// 1, para manter a ordem por nome. O catálogo é trocado sob lock e os arquivos
// antigos são apagados quando nenhuma leitura em andamento os usa mais.
//
// Fluxo de chamadas:
//   - Iniciada por: NewInMemEngine
//   - Chama: ReadAllFromSSTable, WriteSSTable, NewBloomFilter, newSSTableEntry, (*ssTable).markDeletedAndRelease
func (e *InMemEngine) compactionWorker() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for range ticker.C {
		e.mu.RLock()
		if len(e.sstables) < 3 {
			e.mu.RUnlock()
			continue
		}
		tablesToCompact := make([]*ssTable, len(e.sstables))
		copy(tablesToCompact, e.sstables)
		e.mu.RUnlock()

		compactedMap := make(map[string]KVPair)
		for _, table := range tablesToCompact {
			pairs, err := ReadAllFromSSTable(table.path)
			if err != nil {
				continue
			}
			for _, kv := range pairs {
				compactedMap[string(kv.Key)] = kv
			}
		}

		finalPairs := make([]KVPair, 0, len(compactedMap))
		for _, kv := range compactedMap {
			if !kv.Tombstone {
				finalPairs = append(finalPairs, kv)
			}
		}
		sort.Slice(finalPairs, func(i, j int) bool {
			return bytes.Compare(finalPairs[i].Key, finalPairs[j].Key) < 0
		})

		// Preserva a ordem cronológica em caso de reinicialização mesmo se um flush
		// ocorrer em paralelo durante a compactação.
		compactedTS := time.Now().UnixNano()
		if lastTS, err := parseSSTableTimestamp(tablesToCompact[len(tablesToCompact)-1].path); err == nil {
			compactedTS = lastTS + 1
		}
		compactedFilename := fmt.Sprintf("sstable_%d.data", compactedTS)

		if err := WriteSSTable(finalPairs, compactedFilename); err != nil {
			fmt.Println("[Worker de Compactação] Erro na escrita:", err)
			continue
		}

		newFilter := NewBloomFilter(len(finalPairs), BloomFalsePositiveRate)
		for _, kv := range finalPairs {
			newFilter.Add(kv.Key)
		}
		newTable := newSSTableEntry(compactedFilename, newFilter)

		e.mu.Lock()
		updatedSSTables := make([]*ssTable, 0, 1+len(e.sstables)-len(tablesToCompact))
		updatedSSTables = append(updatedSSTables, newTable)
		updatedSSTables = append(updatedSSTables, e.sstables[len(tablesToCompact):]...)
		e.sstables = updatedSSTables
		e.mu.Unlock()

		for _, table := range tablesToCompact {
			table.markDeletedAndRelease()
		}
	}
}

// maybeRotateMemTable troca a MemTable cheia por uma nova e a envia ao flushWorker.
//
// Se já houver maxImmutableTables árvores esperando o flush, espera em flushCond
// até o disco liberar espaço, o que segura as escritas quando o disco não
// acompanha. Se outra goroutine já tiver feito a troca, não faz nada.
//
// Parâmetros:
//   - fullTree: a MemTable que atingiu MemTableLimit.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Put, (*InMemEngine).Delete
func (e *InMemEngine) maybeRotateMemTable(fullTree *BWTree) {
	e.mu.Lock()
	defer e.mu.Unlock()

	for e.activeTree == fullTree && len(e.immutableTrees) >= maxImmutableTables {
		e.flushCond.Wait()
	}

	if e.activeTree != fullTree {
		return
	}

	e.immutableTrees = append(e.immutableTrees, fullTree)
	e.activeTree = NewBWTree()
	e.flushCh <- fullTree
}

// Put grava o par na MemTable ativa e, se ela atingiu MemTableLimit, inicia a
// troca por uma nova.
//
// Parâmetros:
//   - key: chave.
//   - value: valor.
//
// Retorno:
//   - error: erro devolvido pela BWTree (sempre nil na implementação atual).
//
// Fluxo de chamadas:
//   - Chamada por: (*CommandHandler).Handle (handler/handler.go), via db.DBEngine
//   - Chama: (*BWTree).Put, (*BWTree).Len, (*InMemEngine).maybeRotateMemTable
func (e *InMemEngine) Put(key []byte, value []byte) error {
	e.mu.RLock()
	active := e.activeTree
	err := active.Put(key, value)
	needFlush := active.Len() >= MemTableLimit
	e.mu.RUnlock()

	if needFlush {
		e.maybeRotateMemTable(active)
	}
	return err
}

// Get procura a chave da camada mais nova para a mais antiga: MemTable ativa,
// MemTables imutáveis e SSTables. A primeira camada que conhece a chave decide o
// resultado; uma tombstone encerra a busca com ErrKeyNotFound.
//
// Antes de abrir uma SSTable, consulta o Bloom filter dela para pular arquivos
// que certamente não têm a chave. As SSTables usadas ficam com uma referência
// durante a busca, para que a compactação não as apague no meio da leitura.
//
// Parâmetros:
//   - key: chave buscada.
//
// Retorno:
//   - []byte: valor mais recente da chave.
//   - error: ErrKeyNotFound se a chave não existir ou tiver sido removida.
//
// Fluxo de chamadas:
//   - Chamada por: (*CommandHandler).Handle (handler/handler.go), via db.DBEngine
//   - Chama: (*BWTree).Get, (*BloomFilter).MightContain, FindInSSTable, (*ssTable).acquire, (*ssTable).release
func (e *InMemEngine) Get(key []byte) ([]byte, error) {
	e.mu.RLock()
	active := e.activeTree
	immutables := make([]*BWTree, len(e.immutableTrees))
	copy(immutables, e.immutableTrees)
	tables := make([]*ssTable, len(e.sstables))
	copy(tables, e.sstables)
	for _, t := range tables {
		t.acquire()
	}
	e.mu.RUnlock()

	defer func() {
		for _, t := range tables {
			t.release()
		}
	}()

	val, err := active.Get(key)
	if err == nil {
		return val, nil
	}
	if err == errTombstone {
		return nil, ErrKeyNotFound
	}

	for _, imm := range slices.Backward(immutables) {
		val, err = imm.Get(key)
		if err == nil {
			return val, nil
		}
		if err == errTombstone {
			return nil, ErrKeyNotFound
		}
	}

	for _, table := range slices.Backward(tables) {
		if !table.filter.MightContain(key) {
			continue
		}

		e.diskLookups.Add(1)
		val, err := FindInSSTable(key, table.path)
		if err == nil {
			return val, nil
		}
		if err == errTombstone {
			return nil, ErrKeyNotFound
		}
	}

	return nil, ErrKeyNotFound
}

// Delete grava uma tombstone para a chave na MemTable ativa, escondendo versões
// mais antigas que estejam em outras camadas. A chave só some do disco na
// próxima compactação.
//
// Parâmetros:
//   - key: chave a remover.
//
// Retorno:
//   - error: erro devolvido pela BWTree (sempre nil na implementação atual).
//
// Fluxo de chamadas:
//   - Chamada por: (*CommandHandler).Handle (handler/handler.go), via db.DBEngine
//   - Chama: (*BWTree).PutTombstone, (*BWTree).Len, (*InMemEngine).maybeRotateMemTable
func (e *InMemEngine) Delete(key []byte) error {
	e.mu.RLock()
	active := e.activeTree
	err := active.PutTombstone(key)
	needFlush := active.Len() >= MemTableLimit
	e.mu.RUnlock()

	if needFlush {
		e.maybeRotateMemTable(active)
	}
	return err
}
