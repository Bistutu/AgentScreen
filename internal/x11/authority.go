package x11

import (
	"crypto/rand"
	"encoding/binary"
)

const authProtocol = "MIT-MAGIC-COOKIE-1"

// The file belongs to one isolated X server. Wildcard family and a zero-length
// display number let clients use it after Xvfb chooses the display with -displayfd.
func Authority() ([]byte, error) {
	cookie := make([]byte, 16)
	if _, err := rand.Read(cookie); err != nil {
		return nil, err
	}
	record := []byte{255, 255, 0, 0, 0, 0}
	record = binary.BigEndian.AppendUint16(record, uint16(len(authProtocol)))
	record = append(record, authProtocol...)
	record = binary.BigEndian.AppendUint16(record, uint16(len(cookie)))
	return append(record, cookie...), nil
}
