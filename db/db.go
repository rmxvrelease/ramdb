package db

// Adicionado para o bytes.Compare

// Adicionado para o os.Remove

// DBEngine define o contrato comum para operações chave-valor suportadas por todos
// os motores de armazenamento do RamDB.
//
// Implementações neste pacote:
//   - *InMemEngine (in_memory_db.go)
//   - *PureMemEngine (pure_memory_db.go)
//   - *InDiskEngine (in_disk_db.go)
//
// Fluxo de chamadas:
//   - Utilizada por: pacotes externos (camada de handler/server/cmd) para abstrair o motor ativo.
type DBEngine interface {

	// Delete remove a chave especificada do armazenamento.
	//
	// Parâmetros:
	//   - key: identificador binário da chave a ser removida.
	//
	// Retorno:
	//   - error: nil em caso de sucesso ou falha de I/O.
	Delete(key []byte) error

	// Get recupera o valor associado à chave informada.
	//
	// Parâmetros:
	//   - key: identificador binário da chave buscada.
	//
	// Retorno:
	//   - []byte: valor associado à chave.
	//   - error: ErrKeyNotFound se a chave não existir ou estiver marcada com Tombstone, ou erro de I/O.
	Get(key []byte) ([]byte, error)

	// Put insere um novo par chave-valor ou sobrescreve o valor de uma chave existente.
	//
	// Parâmetros:
	//   - key: identificador binário da chave.
	//   - value: dados binários a serem armazenados.
	//
	// Retorno:
	//   - error: nil em caso de sucesso ou falha durante a persistência.
	Put(key []byte, value []byte) error
}
