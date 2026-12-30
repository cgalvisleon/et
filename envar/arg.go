package envar

import (
	"os"
	"strconv"
	"strings"
)

/**
* ArgStr: returns the value that follows the flag name in the command line and keeps it in the config; the flag is compared in lowercase
* @param name, defaultVal string
* @return string, bool (false if the flag or its value is missing)
**/
func ArgStr(name, defaultVal string) (string, bool) {
	for i, arg := range os.Args[1:] {
		if arg == strings.ToLower(name) {
			n := len(os.Args)
			if n < i+3 {
				return defaultVal, false
			}
			value := os.Args[i+2]
			config.setValue(name, value)
			return value, true
		}
	}

	return defaultVal, false
}

/**
* ArgInt: returns a command line flag as an int
* @param name string, defaultVal int
* @return int, bool (false if it is missing or is not a number)
**/
func ArgInt(name string, defaultVal int) (int, bool) {
	val, ok := ArgStr(name, strconv.Itoa(defaultVal))
	if !ok {
		return defaultVal, false
	}

	result, err := strconv.Atoi(val)
	if err != nil {
		return defaultVal, false
	}

	return result, true
}

/**
* ArgInt64: returns a command line flag as an int64
* @param name string, defaultVal int64
* @return int64, bool (false if it is missing or is not a number)
**/
func ArgInt64(name string, defaultVal int64) (int64, bool) {
	s := strconv.FormatInt(defaultVal, 10)
	val, ok := ArgStr(name, s)
	if !ok {
		return defaultVal, false
	}

	result, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return defaultVal, false
	}

	return result, true
}

/**
* ArgFloat64: returns a command line flag as a float64
* @param name string, defaultVal float64
* @return float64, bool (false if it is missing or is not a number)
**/
func ArgFloat64(name string, defaultVal float64) (float64, bool) {
	s := strconv.FormatFloat(defaultVal, 'f', -1, 64)
	val, ok := ArgStr(name, s)
	if !ok {
		return defaultVal, false
	}

	result, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return defaultVal, false
	}

	return result, true
}

/**
* ArgBool: returns a command line flag as a bool; the flag needs a value (-debug true)
* @param name string, defaultVal bool
* @return bool, bool (false if it is missing or is not a boolean)
**/
func ArgBool(name string, defaultVal bool) (bool, bool) {
	s := strconv.FormatBool(defaultVal)
	val, ok := ArgStr(name, s)
	if !ok {
		return defaultVal, false
	}

	result, err := strconv.ParseBool(val)
	if err != nil {
		return defaultVal, false
	}

	return result, true
}
