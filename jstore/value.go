package jstore

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"unicode/utf8"
)

// Valores indexados: cada valor se codifica en bytes que se ordenan como el valor (comparar bytes = comparar
// valores), y la clave de un índice es la concatenación de sus valores más el id (8 B).
const (
	tagNull  = 0x01 // campo ausente o null (solo en un índice de varios campos)
	tagBool  = 0x02 // + 1 B: 0 falso, 1 verdadero
	tagNum   = 0x03 // + 8 B: el float64 con el bit de signo invertido (positivos) o todos invertidos (negativos)
	tagText  = 0x04 // + el texto con 0x00 escrito 0x00 0xFF, + 0x00 0x01 al final
	idBytes  = 8    // el id al final de cada clave
	maxKey   = 1024 // largo máximo de una clave del ordenado, con el id
	maxValue = 200  // largo máximo de un valor del bitmap
)

/**
* docOf da el documento del que se sacan los campos: el mapa tal cual si data es uno (et.Json o map[string]any), si no
* el JSON guardado leído de nuevo.
* @param data any: lo que recibió Insert o Update (nil si solo hay bytes)
* @param raw []byte: los bytes que se guardan
* @return any: nil si raw no es JSON
**/
func docOf(data any, raw []byte) any {
	if data != nil {
		if _, ok := data.(map[string]any); ok {
			return data
		}
		if v := reflect.ValueOf(data); v.Kind() == reflect.Map && v.Type().Key().Kind() == reflect.String {
			return data
		}
	}
	var doc any
	if len(raw) == 0 || json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	return doc
}

/**
* fieldOf sigue una ruta («a.b») dentro de un documento.
* @param doc any: un mapa con llaves de texto
* @param path []string: la ruta partida en sus nombres
* @return any: el valor, nil si falta
**/
func fieldOf(doc any, path []string) any {
	for _, name := range path {
		switch m := doc.(type) {
		case map[string]any:
			doc = m[name]
		case nil:
			return nil
		default:
			v := reflect.ValueOf(doc)
			if v.Kind() != reflect.Map || v.Type().Key().Kind() != reflect.String {
				return nil
			}
			f := v.MapIndex(reflect.ValueOf(name).Convert(v.Type().Key()))
			if !f.IsValid() {
				return nil
			}
			doc = f.Interface()
		}
	}
	return doc
}

/**
* scalar lleva un valor a lo que se indexa, igual a como queda al leer el JSON guardado: nil, bool, float64 o string.
* Los tipos que no conoce pasan por JSON, como se guardan.
* @param v any
* @return any, bool: false si es un objeto o una lista (no se indexa)
**/
func scalar(v any) (any, bool) {
	switch x := v.(type) {
	case nil, bool, float64:
		return x, true
	case string:
		if utf8.ValidString(x) {
			return x, true
		}
	case int:
		return float64(x), true
	case int8:
		return float64(x), true
	case int16:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint:
		return float64(x), true
	case uint8:
		return float64(x), true
	case uint16:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, false
	}
	var out any
	if json.Unmarshal(b, &out) != nil {
		return nil, false
	}
	switch out.(type) {
	case map[string]any, []any:
		return nil, false
	}
	return out, true
}

/**
* appendValue agrega a b un valor escalar codificado conservando el orden: null < falso < verdadero < números < textos.
* @param b []byte
* @param v any: nil, bool, float64 o string (lo que da scalar)
* @return []byte
**/
func appendValue(b []byte, v any) []byte {
	switch x := v.(type) {
	case bool:
		if x {
			return append(b, tagBool, 1)
		}
		return append(b, tagBool, 0)
	case float64:
		if x == 0 {
			x = 0 // -0 y 0 son el mismo valor
		}
		bits := math.Float64bits(x)
		if bits&(1<<63) == 0 {
			bits ^= 1 << 63
		} else {
			bits = ^bits
		}
		return binary.BigEndian.AppendUint64(append(b, tagNum), bits)
	case string:
		b = append(b, tagText)
		for i := 0; i < len(x); i++ {
			if x[i] == 0 {
				b = append(b, 0, 0xFF)
				continue
			}
			b = append(b, x[i])
		}
		return append(b, 0, 1)
	}
	return append(b, tagNull)
}

// splitPath parte cada campo de un índice en su ruta.
func splitPath(fields []string) [][]string {
	out := make([][]string, len(fields))
	for i, f := range fields {
		out[i] = strings.Split(f, ".")
	}
	return out
}

/**
* valueOf da los valores de un registro para un índice, codificados, sin el id.
* @param ix *index
* @param doc any: el documento (docOf)
* @return []byte, error: nil si el registro no entra (ningún campo presente); ErrIndexKey si es muy largo
**/
func (ix *index) valueOf(doc any) ([]byte, error) {
	if doc == nil {
		return nil, nil
	}
	var b []byte
	present := false
	for _, path := range ix.paths {
		v, ok := scalar(fieldOf(doc, path))
		if !ok {
			v = nil
		}
		present = present || v != nil
		b = appendValue(b, v)
	}
	if !present {
		return nil, nil
	}
	if ix.def.Kind == IndexBitmap && len(b) > maxValue || len(b)+idBytes > maxKey {
		return nil, ErrIndexKey
	}
	return b, nil
}

/**
* prefixOf codifica el valor de una consulta: uno solo (el primer campo) o una lista con los primeros campos.
* @param ix *index
* @param value any: un escalar o []any de a lo más tantos valores como campos
* @return []byte, error: ErrIndexValue si no se puede indexar
**/
func (ix *index) prefixOf(value any) ([]byte, error) {
	values, ok := value.([]any)
	if !ok {
		values = []any{value}
	}
	if len(values) == 0 || len(values) > len(ix.paths) {
		return nil, ErrIndexValue
	}
	var b []byte
	for _, v := range values {
		s, ok := scalar(v)
		if !ok {
			return nil, ErrIndexValue
		}
		b = appendValue(b, s)
	}
	return b, nil
}

// withID agrega el id al final de un valor codificado: la clave del índice; nil sigue siendo nil.
func withID(value []byte, id ID) []byte {
	if value == nil {
		return nil
	}
	key := make([]byte, len(value), len(value)+idBytes)
	copy(key, value)
	return binary.BigEndian.AppendUint64(key, uint64(id))
}

// idOf es el id del final de una clave.
func idOf(key []byte) ID {
	return ID(binary.BigEndian.Uint64(key[len(key)-idBytes:]))
}

// hasNull dice si alguno de los valores codificados es null: en un único, esa clave no choca con nadie.
func hasNull(value []byte) bool {
	for i := 0; i < len(value); {
		switch value[i] {
		case tagNull:
			return true
		case tagBool:
			i += 2
		case tagNum:
			i += 9
		default:
			j := i + 1
			for j+1 < len(value) && !(value[j] == 0 && value[j+1] == 1) {
				j++
			}
			i = j + 2
		}
	}
	return false
}

// successor es la menor clave mayor que todas las que empiezan por p; nil si no hay (sin tope).
func successor(p []byte) []byte {
	b := bytes.Clone(p)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xFF {
			b[i]++
			return b[:i+1]
		}
	}
	return nil
}
