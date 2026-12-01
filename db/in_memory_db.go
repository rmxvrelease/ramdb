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

var ErrKeyNotFound = errors.New("chave não encontrada")
var errTombstone = errors.New("internal: tombstone")

// KVPair é a struct usada pelo rbtree.go e sstable.go
type KVPair struct {
	Key       []byte
	Value     []byte
	Tombstone bool
}

const (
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

func newSSTableEntry(path string, filter *BloomFilter) *ssTable {
	t := &ssTable{path: path, filter: filter}
	t.refs.Store(1) // referência pertencente ao catálogo e.sstables
	return t
}

func (t *ssTable) acquire() {
	t.refs.Add(1)
}

func (t *ssTable) release() {
	if t.refs.Add(-1) == 0 && t.deleted.Load() {
		os.Remove(t.path)
	}
}

func (t *ssTable) markDeletedAndRelease() {
	t.deleted.Store(true)
	t.release()
}

// InMemEngine controla a MemTable ativa, a fila de MemTables imutáveis e o catálogo de SSTables em disco.
type InMemEngine struct {
	mu             sync.RWMutex
	flushCond      *sync.Cond
	activeTree     *RBTree
	immutableTrees []*RBTree    // da mais antiga para a mais nova
	sstables       []*ssTable   // catálogo do disco, do mais antigo para o mais novo
	flushCh        chan *RBTree // capacidade igual a maxImmutableTables
	diskLookups    atomic.Int64 // quantas vezes o Get precisou abrir um SSTable
}

// NewInMemEngine inicializa o motor de armazenamento LSM-Tree.
func NewInMemEngine() *InMemEngine {
	sstables := loadSSTables()
	e := &InMemEngine{
		activeTree: NewRBTree(),
		sstables:   sstables,
		flushCh:    make(chan *RBTree, maxImmutableTables),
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

func parseSSTableTimestamp(path string) (int64, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "sstable_"), ".data")
	return strconv.ParseInt(name, 10, 64)
}

func newFilterFromKeys(keys [][]byte) *BloomFilter {
	filter := NewBloomFilter(len(keys), BloomFalsePositiveRate)
	for _, key := range keys {
		filter.Add(key)
	}
	return filter
}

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

func (e *InMemEngine) maybeRotateMemTable(fullTree *RBTree) {
	e.mu.Lock()
	defer e.mu.Unlock()

	for e.activeTree == fullTree && len(e.immutableTrees) >= maxImmutableTables {
		e.flushCond.Wait()
	}

	if e.activeTree != fullTree {
		return
	}

	e.immutableTrees = append(e.immutableTrees, fullTree)
	e.activeTree = NewRBTree()
	e.flushCh <- fullTree
}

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

func (e *InMemEngine) Get(key []byte) ([]byte, error) {
	e.mu.RLock()
	active := e.activeTree
	immutables := make([]*RBTree, len(e.immutableTrees))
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
