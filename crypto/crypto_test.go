package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"strings"
	"testing"

	"github.com/cgalvisleon/et/envar"
)

// vector: «s3cr3t-pässword» cifrado con SECRET «test-secret» y el nonce 00..0b por el algoritmo de cstudio y core-studio
const vector = "AAECAwQFBgcICQoLNKqp56SvC+QGGiyjauYRB3s06O21owXeLf5Dvwdk6c8="

// legacyEncrypt: el encryptSecret de cstudio (migration_conn.go) y el Encrypt de core-studio (helpers/secret.go), copiados
func legacyEncrypt(t *testing.T, prefix, secret, plain string) string {
	t.Helper()
	key := sha256.Sum256([]byte(secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatal(err)
	}
	return prefix + base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil))
}

func TestVector(t *testing.T) {
	for _, prefix := range []string{PrefixV1, PrefixEnc} {
		c, err := New("test-secret", Options{Prefix: prefix})
		if err != nil {
			t.Fatal(err)
		}
		nonce := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
		got, err := c.seal(nonce, "s3cr3t-pässword")
		if err != nil {
			t.Fatal(err)
		}
		if got != prefix+vector {
			t.Fatalf("%s: %s", prefix, got)
		}
		plain, err := c.Decrypt(prefix + vector)
		if err != nil || plain != "s3cr3t-pässword" {
			t.Fatalf("%s: %q %v", prefix, plain, err)
		}
	}
}

func TestLegacyCompatible(t *testing.T) {
	c, _ := New("otra-clave", Options{})
	stored := legacyEncrypt(t, PrefixV1, "otra-clave", "clave de la base")
	if plain, err := c.Decrypt(stored); err != nil || plain != "clave de la base" {
		t.Fatalf("%q %v", plain, err)
	}

	enc, _ := New("otra-clave", Options{Prefix: PrefixEnc, Passthrough: true})
	stored = legacyEncrypt(t, PrefixEnc, "otra-clave", "token")
	if plain, err := enc.Decrypt(stored); err != nil || plain != "token" {
		t.Fatalf("%q %v", plain, err)
	}
}

func TestRoundTrip(t *testing.T) {
	c, _ := New("k", Options{})
	a, err := c.Encrypt("hola")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := c.Encrypt("hola")
	if a == b || !strings.HasPrefix(a, PrefixV1) {
		t.Fatalf("nonce not random or prefix missing: %s %s", a, b)
	}
	if plain, err := c.Decrypt(a); err != nil || plain != "hola" {
		t.Fatalf("%q %v", plain, err)
	}
	if v, err := c.Encrypt(""); v != "" || err != nil {
		t.Fatal("empty")
	}
	if v, err := c.Decrypt(""); v != "" || err != nil {
		t.Fatal("empty decrypt")
	}

	other, _ := New("otra", Options{})
	if _, err := other.Decrypt(a); err == nil {
		t.Fatal("wrong key decrypted")
	}
	for _, bad := range []string{"plain", "v1:@@@", "v1:AAAA", a[:len(a)-4] + "AAAA"} {
		if _, err := c.Decrypt(bad); err == nil {
			t.Fatalf("%q decrypted", bad)
		}
	}

	pass, _ := New("k", Options{Prefix: PrefixEnc, Passthrough: true})
	if v, _ := pass.Decrypt("en claro"); v != "en claro" {
		t.Fatal("passthrough decrypt")
	}
	sealed, _ := pass.Encrypt("x")
	if again, _ := pass.Encrypt(sealed); again != sealed {
		t.Fatal("passthrough encrypt twice")
	}

	if s, err := Encrypt("y", "k"); err != nil {
		t.Fatal(err)
	} else if plain, err := Decrypt(s, "k"); err != nil || plain != "y" {
		t.Fatalf("%q %v", plain, err)
	}
	if _, err := New("", Options{}); err == nil {
		t.Fatal("empty secret accepted")
	}
}

func TestFromEnv(t *testing.T) {
	envar.SetStr("CRYPTO_TEST_A", "")
	envar.SetStr("CRYPTO_TEST_B", "test-secret")
	c, err := FromEnv(Options{}, "CRYPTO_TEST_A", "CRYPTO_TEST_B")
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := c.Decrypt(PrefixV1 + vector); err != nil || plain != "s3cr3t-pässword" {
		t.Fatalf("%q %v", plain, err)
	}
	if _, err := FromEnv(Options{}, "CRYPTO_TEST_A"); err == nil {
		t.Fatal("missing secret accepted")
	}
}

func TestHint(t *testing.T) {
	cases := []struct{ got, want string }{
		{KeyHint(""), ""},
		{KeyHint("corto"), Mask},
		{KeyHint("abcdefghijxyz"), "abc" + Mask + "xyz"},
		{KeyHint("ñandú-largo-ü"), "ñan" + Mask + "o-ü"},
		{Hint("sk-1234567890", 0, 4, 0, "…"), "…7890"},
		{Hint("ab", 0, 4, 0, "…"), "…ab"},
		{Hint("abcdefghijkl", 6, 6, 0, Mask), "abcdef" + Mask + "ghijkl"},
	}
	for i, c := range cases {
		if c.got != c.want {
			t.Fatalf("case %d: %q, want %q", i, c.got, c.want)
		}
	}
}
