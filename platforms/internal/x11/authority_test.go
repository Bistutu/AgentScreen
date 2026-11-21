package x11

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestAuthorityFormatAndEntropy(t *testing.T) {
	record, err := Authority()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(record[:6], []byte{255, 255, 0, 0, 0, 0}) {
		t.Fatal("authority family or wildcard display number is incorrect")
	}
	protocolLength := int(binary.BigEndian.Uint16(record[6:8]))
	if string(record[8:8+protocolLength]) != authProtocol {
		t.Fatal("unexpected authentication protocol")
	}
	data := record[8+protocolLength:]
	if binary.BigEndian.Uint16(data[:2]) != 16 || len(data[2:]) != 16 {
		t.Fatal("invalid cookie size")
	}
	second, err := Authority()
	if err != nil || bytes.Equal(second, record) {
		t.Fatal("leases must have distinct cookies")
	}
}
