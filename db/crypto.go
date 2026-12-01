package db

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"io"
)

// devEncryptionKey é a chave AES-256 (32 bytes) fixa no código, só para
// desenvolvimento. Não use para proteger dados reais.
var devEncryptionKey = []byte("ramdb-super-secret-key-32-bytes!")

// Encrypt encripta o payload com AES-GCM-256 usando devEncryptionKey.
//
// Um nonce aleatório é gerado a cada chamada e colocado no início do resultado,
// para que Decrypt precise apenas do ciphertext.
//
// Parâmetros:
//   - payload: dados em claro.
//
// Retorno:
//   - []byte: nonce seguido do ciphertext autenticado.
//   - error: erro de inicialização da cifra ou de leitura de bytes aleatórios.
//
// Fluxo de chamadas:
//   - Chamada por: testes (crypto_test.go); nenhum motor usa encriptação hoje.
func Encrypt(payload []byte) ([]byte, error) {
	block, err := aes.NewCipher(devEncryptionKey)
	if err != nil {
		return nil, err
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, aesGCM.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}

	ciphertext := aesGCM.Seal(nonce, nonce, payload, nil)
	return ciphertext, nil
}

// Decrypt abre o payload encriptado usando AES-GCM-256 (Exige APENAS o ciphertext)
func Decrypt(ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(devEncryptionKey)
	if err != nil {
		return nil, err
	}

	aesGCM, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := aesGCM.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, errors.New("ciphertext muito curto")
	}

	nonce, ciphertext := ciphertext[:nonceSize], ciphertext[nonceSize:]

	plaintext, err := aesGCM.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, err
	}

	return plaintext, nil
}
