package db

import (
	"hash/fnv"
	"math"
)

// BloomFilter implementa um filtro probabilístico em memória
// utilizado para descartar rapidamente arquivos SSTable que certamente não contêm
// uma chave buscada, evitando leituras desnecessárias em disco.
//
// O filtro nunca produz falsos negativos, mas pode produzir falsos positivos
// conforme a taxa configurada em NewBloomFilter.
type BloomFilter struct {
	bits      []uint64
	numBits   uint64
	numHashes uint64
}

// NewBloomFilter calcula o tamanho ótimo do vetor de bits e a quantidade de funções
// de hash para comportar a quantidade esperada de chaves dentro da taxa de falsos positivos.
//
// O número de bits é arredondado para cima até o próximo múltiplo de 64 (palavras uint64),
// garantindo no mínimo 1 chave esperada e 1 função de hash.
//
// Parâmetros:
//   - expectedKeys: estimativa de chaves que serão inseridas no filtro.
//   - falsePositiveRate: probabilidade desejada de falsos positivos
//
// Retorno:
//   - *BloomFilter: instância pronta para receber chaves via Add.
//
// Fluxo de chamadas:
//   - Chamada por: newFilterFromKeys, (*InMemEngine).flushWorker, (*InMemEngine).compactionWorker (in_memory_db.go)
func NewBloomFilter(expectedKeys int, falsePositiveRate float64) *BloomFilter {
	n := float64(max(expectedKeys, 1))

	m := math.Ceil(-n * math.Log(falsePositiveRate) / (math.Ln2 * math.Ln2))
	k := max(math.Round(m/n*math.Ln2), 1)

	words := (uint64(m) + 63) / 64
	return &BloomFilter{
		bits:      make([]uint64, words),
		numBits:   words * 64,
		numHashes: uint64(k),
	}
}

// Add registra uma chave no filtro ativando numHashes posições no vetor de bits.
//
// As posições são derivadas por double hashing (h1 + i*h2) % numBits a partir de
// bloomHashes, reduzindo o custo computacional para um único cálculo FNV-1a.
//
// Parâmetros:
//   - key: identificador binário da chave a ser adicionada.
//
// Fluxo de chamadas:
//   - Chamada por: newFilterFromKeys, (*InMemEngine).flushWorker, (*InMemEngine).compactionWorker (in_memory_db.go)
//   - Chama: bloomHashes
func (b *BloomFilter) Add(key []byte) {
	h1, h2 := bloomHashes(key)
	for i := uint64(0); i < b.numHashes; i++ {
		pos := (h1 + i*h2) % b.numBits
		b.bits[pos/64] |= 1 << (pos % 64)
	}
}

// MightContain verifica se a chave possivelmente está presente no conjunto representado
// pelo filtro.
//
// Caso o receptor seja nil (por exemplo, se não foi possível reconstruir o filtro de uma
// SSTable na inicialização), retorna true por segurança para forçar a consulta em disco.
//
// Parâmetros:
//   - key: identificador binário da chave consultada.
//
// Retorno:
//   - bool: false garante que a chave NÃO está na SSTable; true indica que ela PODE estar.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Get (in_memory_db.go)
//   - Chama: bloomHashes
func (b *BloomFilter) MightContain(key []byte) bool {
	if b == nil {
		return true
	}
	h1, h2 := bloomHashes(key)
	for i := uint64(0); i < b.numHashes; i++ {
		pos := (h1 + i*h2) % b.numBits
		if b.bits[pos/64]&(1<<(pos%64)) == 0 {
			return false
		}
	}
	return true
}

// bloomHashes gera dois valores de hash independentes de 32 bits (h1 e h2) a partir
// de um único hash FNV-1a de 64 bits da chave, usados na técnica de double hashing.
//
// Parâmetros:
//   - key: slice de bytes da chave a ser hasheada.
//
// Retorno:
//   - h1: 32 bits menos significativos do hash FNV-1a.
//   - h2: 32 bits mais significativos do hash FNV-1a.
//
// Fluxo de chamadas:
//   - Chamada por: (*BloomFilter).Add, (*BloomFilter).MightContain (bloom.go)
//   - Chama: fnv.New64a
func bloomHashes(key []byte) (h1, h2 uint64) {
	h := fnv.New64a()
	h.Write(key)
	sum := h.Sum64()
	return sum & 0xffffffff, sum >> 32
}
