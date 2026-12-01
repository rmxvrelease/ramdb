package db

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
)

const (
	sstableMagic         uint32 = 0x52414D44 // "RAMD"
	sstableFooterSize           = 12         // int64 indexOffset + uint32 magic
	sstableIndexInterval        = 32         // 1 entrada de índice a cada 32 registros
)

type sstableIndexEntry struct {
	key    []byte
	offset int64
}

func WriteSSTable(data []KVPair, filepath string) error {
	var buf bytes.Buffer
	index := make([]sstableIndexEntry, 0, (len(data)/sstableIndexInterval)+1)

	for i, kv := range data {
		if i%sstableIndexInterval == 0 {
			index = append(index, sstableIndexEntry{
				key:    kv.Key,
				offset: int64(buf.Len()),
			})
		}

		var tombByte byte = 0
		if kv.Tombstone {
			tombByte = 1
		}
		buf.WriteByte(tombByte)

		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(kv.Key))); err != nil {
			return err
		}
		buf.Write(kv.Key)

		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(kv.Value))); err != nil {
			return err
		}
		buf.Write(kv.Value)
	}

	indexOffset := int64(buf.Len())

	if err := binary.Write(&buf, binary.LittleEndian, uint32(len(index))); err != nil {
		return err
	}
	for _, entry := range index {
		if err := binary.Write(&buf, binary.LittleEndian, uint32(len(entry.key))); err != nil {
			return err
		}
		buf.Write(entry.key)
		if err := binary.Write(&buf, binary.LittleEndian, entry.offset); err != nil {
			return err
		}
	}

	if err := binary.Write(&buf, binary.LittleEndian, indexOffset); err != nil {
		return err
	}
	if err := binary.Write(&buf, binary.LittleEndian, sstableMagic); err != nil {
		return err
	}

	if err := os.WriteFile(filepath, buf.Bytes(), 0600); err != nil {
		return fmt.Errorf("falha ao gravar arquivo sstable no disco: %w", err)
	}

	return nil
}

func FindInSSTable(searchKey []byte, filepath string) ([]byte, error) {
	f, err := os.Open(filepath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	indexOffset, fileSize, err := readFooter(f)
	if err != nil {
		return nil, err
	}

	index, err := readIndex(f, indexOffset, fileSize)
	if err != nil {
		return nil, err
	}
	if len(index) == 0 || bytes.Compare(searchKey, index[0].key) < 0 {
		return nil, ErrKeyNotFound
	}

	// Encontra o último bloco cujo primeiro registro é <= searchKey.
	blockIdx := sort.Search(len(index), func(i int) bool {
		return bytes.Compare(index[i].key, searchKey) > 0
	}) - 1

	startOffset := index[blockIdx].offset
	endOffset := indexOffset
	if blockIdx+1 < len(index) {
		endOffset = index[blockIdx+1].offset
	}

	blockData := make([]byte, endOffset-startOffset)
	if err := readAtFull(f, blockData, startOffset); err != nil {
		return nil, err
	}

	var found []byte
	var ok bool
	var wasTombstone bool

	err = forEachPair(blockData, func(key, value []byte, isTombstone bool) bool {
		cmp := bytes.Compare(key, searchKey)
		if cmp == 0 {
			found, ok, wasTombstone = value, true, isTombstone
			return false
		}
		if cmp > 0 {
			return false
		}
		return true
	})
	if err != nil {
		return nil, err
	}

	if ok {
		if wasTombstone {
			return nil, errTombstone
		}
		return found, nil
	}
	return nil, ErrKeyNotFound
}

func ReadSSTableKeys(filepath string) ([][]byte, error) {
	data, err := readSSTableDataSection(filepath)
	if err != nil {
		return nil, err
	}

	var keys [][]byte
	err = forEachPair(data, func(key, _ []byte, _ bool) bool {
		keys = append(keys, key)
		return true
	})
	return keys, err
}

func ReadAllFromSSTable(filepath string) ([]KVPair, error) {
	data, err := readSSTableDataSection(filepath)
	if err != nil {
		return nil, err
	}

	var pairs []KVPair
	err = forEachPair(data, func(key, value []byte, isTombstone bool) bool {
		k := make([]byte, len(key))
		copy(k, key)

		var v []byte
		if value != nil {
			v = make([]byte, len(value))
			copy(v, value)
		}

		pairs = append(pairs, KVPair{
			Key:       k,
			Value:     v,
			Tombstone: isTombstone,
		})
		return true
	})
	return pairs, err
}

func readSSTableDataSection(filepath string) ([]byte, error) {
	f, err := os.Open(filepath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	indexOffset, _, err := readFooter(f)
	if err != nil {
		return nil, err
	}
	if indexOffset == 0 {
		return nil, nil
	}

	data := make([]byte, indexOffset)
	if err := readAtFull(f, data, 0); err != nil {
		return nil, err
	}
	return data, nil
}

func readFooter(f *os.File) (indexOffset int64, fileSize int64, err error) {
	stat, err := f.Stat()
	if err != nil {
		return 0, 0, err
	}
	fileSize = stat.Size()
	if fileSize < sstableFooterSize {
		return 0, 0, errors.New("arquivo sstable truncado ou inválido")
	}

	var footer [sstableFooterSize]byte
	if err := readAtFull(f, footer[:], fileSize-sstableFooterSize); err != nil {
		return 0, 0, err
	}

	indexOffset = int64(binary.LittleEndian.Uint64(footer[0:8]))
	magic := binary.LittleEndian.Uint32(footer[8:12])
	if magic != sstableMagic || indexOffset < 0 || indexOffset > fileSize-sstableFooterSize {
		return 0, 0, errors.New("formato de sstable inválido (magic ou offset incorreto)")
	}
	return indexOffset, fileSize, nil
}

func readIndex(f *os.File, indexOffset, fileSize int64) ([]sstableIndexEntry, error) {
	indexLen := (fileSize - sstableFooterSize) - indexOffset
	raw := make([]byte, indexLen)
	if err := readAtFull(f, raw, indexOffset); err != nil {
		return nil, err
	}

	buf := bytes.NewReader(raw)
	var numEntries uint32
	if err := binary.Read(buf, binary.LittleEndian, &numEntries); err != nil {
		return nil, err
	}

	entries := make([]sstableIndexEntry, 0, numEntries)
	for range numEntries {
		var keyLen uint32
		if err := binary.Read(buf, binary.LittleEndian, &keyLen); err != nil {
			return nil, err
		}
		key := make([]byte, keyLen)
		if _, err := io.ReadFull(buf, key); err != nil {
			return nil, err
		}
		var offset int64
		if err := binary.Read(buf, binary.LittleEndian, &offset); err != nil {
			return nil, err
		}
		entries = append(entries, sstableIndexEntry{key: key, offset: offset})
	}
	return entries, nil
}

func readAtFull(f *os.File, buf []byte, offset int64) error {
	n, err := f.ReadAt(buf, offset)
	if err != nil && !(errors.Is(err, io.EOF) && n == len(buf)) {
		return err
	}
	return nil
}

// forEachPair percorre o formato binário [Tombstone][tamChave][chave][tamValor][valor]...
// chamando visit para cada par. Se visit devolver false, a varredura para ali.
func forEachPair(data []byte, visit func(key, value []byte, isTombstone bool) bool) error {
	buf := bytes.NewReader(data)

	for buf.Len() > 0 {
		tombByte, err := buf.ReadByte()
		if err != nil {
			return err
		}
		isTombstone := tombByte == 1

		var keyLen uint32
		if err := binary.Read(buf, binary.LittleEndian, &keyLen); err != nil {
			return err
		}

		key := make([]byte, keyLen)
		if _, err := io.ReadFull(buf, key); err != nil {
			return err
		}

		var valLen uint32
		if err := binary.Read(buf, binary.LittleEndian, &valLen); err != nil {
			return err
		}

		value := make([]byte, valLen)
		if _, err := io.ReadFull(buf, value); err != nil {
			return err
		}

		if !visit(key, value, isTombstone) {
			return nil
		}
	}
	return nil
}
