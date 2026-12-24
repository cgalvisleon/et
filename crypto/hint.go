package crypto

// Mask: lo que reemplaza la parte oculta de un secreto
const Mask = "•••••"

/**
* KeyHint: Los tres primeros y los tres últimos caracteres de un secreto en claro (abc•••••xyz); uno de menos de 10, solo Mask
* @param plain string
* @return string
**/
func KeyHint(plain string) string {
	return Hint(plain, 3, 3, 10, Mask)
}

/**
* Hint: Lo que se muestra de un secreto: head caracteres, mask y tail caracteres; con menos de minLen, solo mask; vacío, vacío
* @param plain string, head, tail, minLen int, mask string
* @return string
**/
func Hint(plain string, head, tail, minLen int, mask string) string {
	if plain == "" {
		return ""
	}

	runes := []rune(plain)
	if len(runes) < minLen {
		return mask
	}
	tail = max(0, min(tail, len(runes)))
	head = max(0, min(head, len(runes)-tail))

	return string(runes[:head]) + mask + string(runes[len(runes)-tail:])
}
