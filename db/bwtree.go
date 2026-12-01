package db

import (
	"bytes"
	"sync"
	"sync/atomic"
)

// Color representa a cor de um nó na Árvore Azul e Branca (Blue ou White),
// usada para manter o balanceamento O(log n) após inserções.
type Color bool

const (
	// Blue identifica um nó azul na Árvore Azul e Branca.
	Blue Color = true
	// White identifica um nó branco na Árvore Azul e Branca.
	White Color = false
)

// Node representa um nó individual da Árvore Azul e Branca armazenando um par
// chave-valor, sua cor, ponteiros estruturais e a flag de remoção lógica.
type Node struct {
	Key       []byte
	Value     []byte
	Color     Color
	Left      *Node
	Right     *Node
	Parent    *Node
	Tombstone bool
}

// BWTree implementa uma Árvore Azul e Branca thread-safe utilizada como MemTable
// ativa e imutável pelo InMemEngine.
//
// Mantém as chaves em ordem lexicográfica para permitir flush ordenado
// em arquivos SSTable e protege acessos concorrentes com sync.RWMutex.
type BWTree struct {
	Root  *Node
	mu    sync.RWMutex
	Size  int
	count atomic.Int64
}

// NewBWTree inicializa e devolve uma Árvore Azul e Branca vazia.
//
// Retorno:
//   - *BWTree: instância pronta para receber inserções e leituras concorrentes.
//
// Fluxo de chamadas:
//   - Chamada por: NewInMemEngine, (*InMemEngine).Put, (*InMemEngine).Delete (in_memory_db.go)
func NewBWTree() *BWTree {
	return &BWTree{}
}

// Get busca o valor associado à chave na árvore sob lock compartilhado de leitura.
//
// Caso a chave exista mas esteja marcada como Tombstone, retorna errTombstone para
// sinalizar ao InMemEngine que a busca não deve continuar nas camadas mais antigas.
//
// Parâmetros:
//   - key: identificador binário da chave buscada.
//
// Retorno:
//   - []byte: valor armazenado para a chave.
//   - error: nil se encontrada; errTombstone se removida logicamente; ErrKeyNotFound se ausente.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Get (in_memory_db.go)
func (t *BWTree) Get(key []byte) ([]byte, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()

	current := t.Root
	for current != nil {
		cmp := bytes.Compare(key, current.Key)
		if cmp == 0 {
			if current.Tombstone {
				return nil, errTombstone
			}
			return current.Value, nil
		} else if cmp < 0 {
			current = current.Left
		} else {
			current = current.Right
		}
	}

	return nil, ErrKeyNotFound
}

// Len devolve o número de chaves na árvore, contando as tombstones. A leitura é
// atômica e não usa o lock da árvore.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Put, (*InMemEngine).Delete (in_memory_db.go)
func (t *BWTree) Len() int {
	return int(t.count.Load())
}

// Put insere um novo par chave-valor na árvore ou atualiza uma chave existente,
// limpando eventual marcação de Tombstone anterior.
//
// Parâmetros:
//   - key: identificador binário da chave.
//   - value: dados binários a serem armazenados.
//
// Retorno:
//   - error: sempre nil na implementação atual.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Put (in_memory_db.go)
//   - Chama: (*BWTree).putInternal
func (t *BWTree) Put(key []byte, value []byte) error {
	return t.putInternal(key, value, false)
}

// PutTombstone registra uma marcação lógica de exclusão (Tombstone) para a chave
// informada, com valor nil.
//
// Na arquitetura LSM-Tree, exclusões não apagam nós fisicamente da MemTable para
// garantir que versões antigas da mesma chave em SSTables de disco sejam ocultadas.
//
// Parâmetros:
//   - key: identificador binário da chave a ser marcada como removida.
//
// Retorno:
//   - error: sempre nil na implementação atual.
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).Delete (in_memory_db.go)
//   - Chama: (*BWTree).putInternal
func (t *BWTree) PutTombstone(key []byte) error {
	return t.putInternal(key, nil, true)
}

// putInternal realiza a inserção padrão em Árvore Binária de Busca sob lock exclusivo,
// atualizando o nó em caso de chave já existente ou inserindo um novo nó azul e
// disparando o rebalanceamento via insertFixup.
//
// Parâmetros:
//   - key: identificador binário da chave.
//   - value: valor associado (nil quando isTombstone é true).
//   - isTombstone: indica se a entrada representa uma remoção lógica.
//
// Retorno:
//   - error: sempre nil na implementação atual.
//
// Fluxo de chamadas:
//   - Chamada por: (*BWTree).Put, (*BWTree).PutTombstone (bwtree.go)
//   - Chama: bytes.Compare, (*BWTree).insertFixup
func (t *BWTree) putInternal(key, value []byte, isTombstone bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	newNode := &Node{
		Key:       key,
		Value:     value,
		Color:     Blue,
		Tombstone: isTombstone,
	}

	var parent *Node
	current := t.Root

	for current != nil {
		parent = current
		cmp := bytes.Compare(newNode.Key, current.Key)

		if cmp == 0 {
			current.Value = value
			current.Tombstone = isTombstone
			return nil
		} else if cmp < 0 {
			current = current.Left
		} else {
			current = current.Right
		}
	}

	newNode.Parent = parent

	if parent == nil {
		t.Root = newNode
	} else if bytes.Compare(newNode.Key, parent.Key) < 0 {
		parent.Left = newNode
	} else {
		parent.Right = newNode
	}

	t.Size++
	t.count.Add(1)
	t.insertFixup(newNode)
	return nil
}

// insertFixup restaura as propriedades da Árvore Azul e Branca após a inserção de um
// novo nó azul, tratando os casos de tio vermelho (recoloração) e tio preto
// (rotações simples e duplas) e garantindo que a raiz permaneça preta.
//
// Parâmetros:
//   - z: ponteiro para o nó recém-inserido a partir do qual o balanceamento sobe.
//
// Fluxo de chamadas:
//   - Chamada por: (*BWTree).putInternal (bwtree.go)
//   - Chama: (*BWTree).leftRotate, (*BWTree).rightRotate
func (t *BWTree) insertFixup(z *Node) {
	for z.Parent != nil && z.Parent.Color == Blue {
		// Se o pai de Z for o filho esquerdo do avô
		if z.Parent == z.Parent.Parent.Left {
			y := z.Parent.Parent.Right // y é o tio de z
			if y != nil && y.Color == Blue {
				// Caso 1: O tio é Vermelho. Recolore pai, tio e avô.
				z.Parent.Color = White
				y.Color = White
				z.Parent.Parent.Color = Blue
				z = z.Parent.Parent
			} else {
				if z == z.Parent.Right {
					// Caso 2: Z é filho direito. Rotação à esquerda no pai.
					z = z.Parent
					t.leftRotate(z)
				}
				// Caso 3: Z é filho esquerdo. Rotação à direita no avô.
				z.Parent.Color = White
				z.Parent.Parent.Color = Blue
				t.rightRotate(z.Parent.Parent)
			}
		} else {
			// Simétrico: o pai de Z é o filho direito do avô
			y := z.Parent.Parent.Left // tio
			if y != nil && y.Color == Blue {
				z.Parent.Color = White
				y.Color = White
				z.Parent.Parent.Color = Blue
				z = z.Parent.Parent
			} else {
				if z == z.Parent.Left {
					z = z.Parent
					t.rightRotate(z)
				}
				z.Parent.Color = White
				z.Parent.Parent.Color = Blue
				t.leftRotate(z.Parent.Parent)
			}
		}
	}
	t.Root.Color = White
}

// leftRotate executa uma rotação à esquerda em torno do nó x, promovendo seu filho
// direito e preservando a ordenação da Árvore Binária de Busca.
//
// Parâmetros:
//   - x: nó pivô da rotação (deve possuir filho direito não nulo).
//
// Fluxo de chamadas:
//   - Chamada por: (*BWTree).insertFixup (bwtree.go)
//   - Chama: nenhuma função externa
func (t *BWTree) leftRotate(x *Node) {
	y := x.Right
	x.Right = y.Left
	if y.Left != nil {
		y.Left.Parent = x
	}
	y.Parent = x.Parent
	if x.Parent == nil {
		t.Root = y
	} else if x == x.Parent.Left {
		x.Parent.Left = y
	} else {
		x.Parent.Right = y
	}
	y.Left = x
	x.Parent = y
}

// rightRotate executa uma rotação à direita em torno do nó x, promovendo seu filho
// esquerdo e preservando a ordenação da Árvore Binária de Busca.
//
// Parâmetros:
//   - x: nó pivô da rotação (deve possuir filho esquerdo não nulo).
//
// Fluxo de chamadas:
//   - Chamada por: (*BWTree).insertFixup (bwtree.go)
//   - Chama: nenhuma função externa
func (t *BWTree) rightRotate(x *Node) {
	y := x.Left
	x.Left = y.Right
	if y.Right != nil {
		y.Right.Parent = x
	}
	y.Parent = x.Parent
	if x.Parent == nil {
		t.Root = y
	} else if x == x.Parent.Right {
		x.Parent.Right = y
	} else {
		x.Parent.Left = y
	}
	y.Right = x
	x.Parent = y
}

// GetAllInOrder extrai todos os pares da árvore em ordem lexicográfica crescente
// de chaves sob lock de leitura, retornando cópias isoladas prontas para gravação em SSTable.
//
// Retorno:
//   - []KVPair: slice ordenado com todos os pares (incluindo Tombstones).
//
// Fluxo de chamadas:
//   - Chamada por: (*InMemEngine).flushWorker (in_memory_db.go)
//   - Chama: (*BWTree).inOrderTraversal
func (t *BWTree) GetAllInOrder() []KVPair {
	t.mu.RLock()
	defer t.mu.RUnlock()

	result := make([]KVPair, 0, t.Size)

	t.inOrderTraversal(t.Root, &result)

	return result
}

// inOrderTraversal percorre a subárvore recursivamente em ordem (esquerda, nó, direita),
// clonando os slices de chave e valor de cada nó para evitar compartilhamento de memória.
//
// Parâmetros:
//   - node: raiz da subárvore atual.
//   - result: ponteiro para o slice acumulador onde os KVPair ordenados são anexados.
//
// Fluxo de chamadas:
//   - Chamada por: (*BWTree).GetAllInOrder e recursivamente por (*BWTree).inOrderTraversal (bwtree.go)
//   - Chama: (*BWTree).inOrderTraversal
func (t *BWTree) inOrderTraversal(node *Node, result *[]KVPair) {
	if node == nil {
		return
	}

	t.inOrderTraversal(node.Left, result)

	keyCopy := make([]byte, len(node.Key))
	copy(keyCopy, node.Key)

	valueCopy := make([]byte, len(node.Value))
	copy(valueCopy, node.Value)

	*result = append(*result, KVPair{
		Key:       keyCopy,
		Value:     valueCopy,
		Tombstone: node.Tombstone,
	})

	t.inOrderTraversal(node.Right, result)
}
