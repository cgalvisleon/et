package utility

import "testing"

func TestNormalizeEmail(t *testing.T) {
	cases := map[string]string{"": "", "   ": "", " Ana@Example.COM ": "ana@example.com"}
	for value, want := range cases {
		got, err := NormalizeEmail(value)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", value, got, err)
		}
	}
	for _, value := range []string{"ana", "ana@x", "a b@x.co", "@x.co"} {
		if _, err := NormalizeEmail(value); err == nil {
			t.Fatalf("%q accepted", value)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	cases := map[string]string{"": "", "  ": "", "+57 (300) 123-4567": "+573001234567", "300 123 4567": "3001234567", "12+34567890": "1234567890"}
	for value, want := range cases {
		got, err := NormalizePhone(value)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", value, got, err)
		}
	}
	for _, value := range []string{"123456", "+123456", "12345678901234567", "abc"} {
		if _, err := NormalizePhone(value); err == nil {
			t.Fatalf("%q accepted", value)
		}
	}
}

func TestHashPassword(t *testing.T) {
	hash, err := HashPassword("secreto1")
	if err != nil {
		t.Fatal(err)
	}
	// La misma salida que core-studio y cstudio: el Sha256 en hex
	if hash != "783aeeecdc14447eb25990cc0ef58afcab0ae674fbf42fb21a5b1ae129be8b8f" {
		t.Fatalf("hash %s", hash)
	}
	if !CheckPassword(hash, "secreto1") || CheckPassword(hash, "otro123") || CheckPassword("", "") {
		t.Fatal("CheckPassword")
	}
	if _, err := HashPassword(""); err == nil {
		t.Fatal("empty accepted")
	}
	if _, err := HashPassword("12345"); err == nil {
		t.Fatal("short accepted")
	}
}
