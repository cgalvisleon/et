package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"github.com/cgalvisleon/et/envar"
)

// Cifrado de secretos (contraseñas de conexiones, llaves de integraciones) con AES-256-GCM: la clave es el SHA-256 del
// secreto del servicio (SECRET) y el texto guardado es prefijo + base64(nonce de 12 bytes + cifrado + etiqueta)

// Los prefijos de los textos cifrados: v1: (cstudio) y enc: (core-studio)
const (
	PrefixV1  = "v1:"
	PrefixEnc = "enc:"
)

// Options: cómo se cifra
type Options struct {
	Prefix      string // la marca del texto cifrado (PrefixV1 si está vacía)
	Passthrough bool   // Encrypt deja igual un texto que ya trae el prefijo y Decrypt devuelve tal cual uno sin él (secretos de antes, en claro)
}

// Cipher: un cifrador de secretos con su clave
type Cipher struct {
	key  [32]byte
	opts Options
}

/**
* New: Un cifrador con la clave SHA-256 de secret
* @param secret string, opts Options
* @return *Cipher, error
**/
func New(secret string, opts Options) (*Cipher, error) {
	if secret == "" {
		return nil, errors.New(MSG_SECRET_REQUIRED)
	}
	if opts.Prefix == "" {
		opts.Prefix = PrefixV1
	}

	return &Cipher{key: sha256.Sum256([]byte(secret)), opts: opts}, nil
}

/**
* FromEnv: Un cifrador con la primera variable de entorno con valor de names (SECRET si no se da ninguna)
* @param opts Options, names ...string
* @return *Cipher, error
**/
func FromEnv(opts Options, names ...string) (*Cipher, error) {
	if len(names) == 0 {
		names = []string{"SECRET"}
	}
	for _, name := range names {
		if secret := envar.GetStr(name, ""); secret != "" {
			return New(secret, opts)
		}
	}

	return nil, errors.New(MSG_SECRET_REQUIRED)
}

/**
* gcm: El AEAD AES-256-GCM de la clave
* @return cipher.AEAD, error
**/
func (c *Cipher) gcm() (cipher.AEAD, error) {
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return nil, err
	}

	return cipher.NewGCM(block)
}

/**
* IsEncrypted: Si un texto trae el prefijo del cifrador
* @param value string
* @return bool
**/
func (c *Cipher) IsEncrypted(value string) bool {
	return strings.HasPrefix(value, c.opts.Prefix)
}

/**
* Encrypt: Cifra un texto (vacío queda vacío) con un nonce aleatorio
* @param plain string
* @return string, error
**/
func (c *Cipher) Encrypt(plain string) (string, error) {
	if plain == "" || (c.opts.Passthrough && c.IsEncrypted(plain)) {
		return plain, nil
	}

	nonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}

	return c.seal(nonce, plain)
}

/**
* seal: Cifra un texto con el nonce dado
* @param nonce []byte, plain string
* @return string, error
**/
func (c *Cipher) seal(nonce []byte, plain string) (string, error) {
	gcm, err := c.gcm()
	if err != nil {
		return "", err
	}

	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return c.opts.Prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

/**
* Decrypt: Descifra un texto de Encrypt (vacío queda vacío; sin prefijo, error o tal cual con Passthrough)
* @param value string
* @return string, error
**/
func (c *Cipher) Decrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if !c.IsEncrypted(value) {
		if c.opts.Passthrough {
			return value, nil
		}
		return "", errors.New(MSG_SECRET_INVALID)
	}

	gcm, err := c.gcm()
	if err != nil {
		return "", err
	}

	sealed, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, c.opts.Prefix))
	if err != nil || len(sealed) < gcm.NonceSize() {
		return "", errors.New(MSG_SECRET_INVALID)
	}
	nonce, data := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	result, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return "", errors.New(MSG_SECRET_INVALID)
	}

	return string(result), nil
}

/**
* Encrypt: Cifra un texto con la clave de secret en el formato v1:
* @param plain, secret string
* @return string, error
**/
func Encrypt(plain, secret string) (string, error) {
	c, err := New(secret, Options{})
	if err != nil {
		return "", err
	}

	return c.Encrypt(plain)
}

/**
* Decrypt: Descifra un texto v1: con la clave de secret
* @param value, secret string
* @return string, error
**/
func Decrypt(value, secret string) (string, error) {
	c, err := New(secret, Options{})
	if err != nil {
		return "", err
	}

	return c.Decrypt(value)
}
