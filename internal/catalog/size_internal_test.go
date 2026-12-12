package catalog

import (
	"strings"
	"testing"
)

func TestCheckSizeRefusesAnIndexReadersWouldRefuse(t *testing.T) {
	if err := checkSize(make([]byte, MaxFileSize)); err != nil {
		t.Fatalf("an index of MaxFileSize bytes: %v", err)
	}
	err := checkSize(make([]byte, MaxFileSize+1))
	if err == nil || !strings.Contains(err.Error(), "index.json: larger than") {
		t.Fatalf("err = %v", err)
	}
}
