package utility

import (
	"regexp"
	"slices"

	"github.com/cgalvisleon/et/strs"
)

var (
	namePattern = regexp.MustCompile(`^[\p{L}\p{M} '‘’.-]*\p{L}[\p{L}\p{M} '‘’.-]*$`)
	uuidPattern = regexp.MustCompile(`^(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

/**
* validate
* @param expr, value string
* @return bool
**/
func validate(expr, val string) bool {
	re := regexp.MustCompile(expr)
	return re.MatchString(val)
}

/**
* ValidStr
* @param val string, min int, notIn []string
* @return bool
**/
func ValidStr(val string, min int, notIn []string) bool {
	v := strs.Replace(val, " ", "")
	return len(v) > min && !slices.Contains(notIn, val)
}

/**
* ValidIn
* @param val string, min int, in []string
* @return bool
**/
func ValidIn(val string, min int, in []string) bool {
	v := strs.Replace(val, " ", "")
	return len(v) > min && slices.Contains(in, val)
}

/**
* ValidId
* @param val string
* @return bool
**/
func ValidId(val string) bool {
	return ValidStr(val, 0, []string{"", "*", "new"})
}

/**
* ValidKey
* @param val string
* @return bool
**/
func ValidKey(val string) bool {
	return ValidStr(val, 0, []string{"-1", "", "*", "new"})
}

/**
* ValidInt
* @param val int, notIn []int
* @return bool
**/
func ValidInt(val int, notIn []int) bool {
	return !slices.Contains(notIn, val)
}

/**
* ValidNum
* @param val float64, notIn []float64
* @return bool
**/
func ValidNum(val float64, notIn []float64) bool {
	return !slices.Contains(notIn, val)
}

/**
* ValidName: Whether the whole text is a name: letters of any language, spaces, ' ‘ ’ - and ., with at least one letter.
* @param val string
* @return bool
**/
func ValidName(val string) bool {
	return namePattern.MatchString(val)
}

/**
* ValidEmail
* @param val string
* @return bool
**/
func ValidEmail(val string) bool {
	return validate(`^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`, val)
}

/**
* ValidPhone
* @param val string
* @return bool
**/
func ValidPhone(val string) bool {
	return validate(`^\d{10}$`, val)
}

/**
* ValidUUID
* @param val string
* @return bool
**/
func ValidUUID(val string) bool {
	return uuidPattern.MatchString(val)
}

/**
* ValidCode
* @param val string
* @return bool
**/

func ValidCode(val string) bool {
	return validate(`^\d{6,}$`, val)
}

/**
* ValidWord
* @param word string
* @return bool
**/
func ValidWord(word string) bool {
	return validate(`^[a-zA-ZáéíóúÁÉÍÓÚñÑ0-9]+$`, word)
}
