package utility

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// DefaultVersion: la primera versión de lo que se publica sin una
const DefaultVersion = "1.0.0"

// versionPattern: una versión semántica con prerelease y build opcionales (1.2.3-beta.1+build)
var versionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

/**
* Semver: Las tres partes de una versión estricta MAYOR.MENOR.PARCHE (sin prefijo, sufijo ni ceros a la izquierda)
* @param value string
* @return [3]int, error
**/
func Semver(value string) ([3]int, error) {
	result := [3]int{}
	parts := strings.Split(strings.TrimSpace(value), ".")
	if len(parts) != 3 {
		return result, fmt.Errorf(MSG_VERSION_INVALID, value)
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || part == "" || (len(part) > 1 && part[0] == '0') || strings.ContainsAny(part, "+-") {
			return result, fmt.Errorf(MSG_VERSION_INVALID, value)
		}
		result[i] = n
	}

	return result, nil
}

/**
* ValidVersion: Si una versión es semántica, con prerelease y build opcionales (1.2.3, 1.2.3-beta+1)
* @param value string
* @return bool
**/
func ValidVersion(value string) bool {
	return versionPattern.MatchString(value)
}

/**
* VersionParts: Los números mayor, menor y parche de una versión, tolerante: sin «-…» ni «+…», lo que falta o no es número vale 0
* @param version string
* @return [3]int
**/
func VersionParts(version string) [3]int {
	result := [3]int{}
	core, _, _ := strings.Cut(strings.TrimSpace(version), "+")
	core, _, _ = strings.Cut(core, "-")
	for i, part := range strings.SplitN(core, ".", 3) {
		result[i], _ = strconv.Atoi(part)
	}

	return result
}

/**
* CompareVersion: Compara dos versiones por mayor, menor y parche (VersionParts)
* @param a, b string
* @return int -1 si a es menor, 0 si son iguales, 1 si a es mayor
**/
func CompareVersion(a, b string) int {
	partsA := VersionParts(a)
	partsB := VersionParts(b)
	for i := range partsA {
		if partsA[i] != partsB[i] {
			if partsA[i] < partsB[i] {
				return -1
			}
			return 1
		}
	}

	return 0
}

/**
* NextPatch: La versión con el parche siguiente (VersionParts); vacía, DefaultVersion
* @param version string
* @return string
**/
func NextPatch(version string) string {
	if version == "" {
		return DefaultVersion
	}

	parts := VersionParts(version)
	return fmt.Sprintf("%d.%d.%d", parts[0], parts[1], parts[2]+1)
}

/**
* NextVersion: La versión que se publica: la pedida (estricta y mayor que la última) o el parche siguiente de la última;
* sin ninguna publicada, la del borrador si es válida o DefaultVersion
* @param requested, last, draft string
* @return string, error
**/
func NextVersion(requested, last, draft string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		if _, err := Semver(requested); err != nil {
			return "", err
		}
		if last != "" && CompareVersion(requested, last) <= 0 {
			return "", fmt.Errorf(MSG_VERSION_NOT_GREATER, requested, last)
		}
		return requested, nil
	}
	if last == "" {
		if _, err := Semver(draft); err == nil {
			return draft, nil
		}
		return DefaultVersion, nil
	}

	v, err := Semver(last)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]+1), nil
}
