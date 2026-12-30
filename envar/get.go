package envar

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

/**
* Get: returns a variable from memory or, the first time, from the environment; the name is read in uppercase
* @param name string, def interface{}
* @return interface{} (def if it is empty)
**/
func Get(name string, def interface{}) interface{} {
	name = strings.ToUpper(name)
	result, exists := config.getValue(name)
	if !exists {
		result = os.Getenv(name)
		config.setValue(name, result)
	}

	if result == nil || result == "" {
		return def
	}

	return result
}

/**
* GetStr: returns a variable as a string
* @param name, def string
* @return string (def if it is empty)
**/
func GetStr(name, def string) string {
	result := Get(name, def)
	if result == "" {
		return def
	}

	return fmt.Sprintf("%v", result)
}

/**
* GetInt: returns a variable as an int
* @param name string, def int
* @return int (def if it is empty or is not a number)
**/
func GetInt(name string, def int) int {
	result := GetStr(name, strconv.Itoa(def))
	val, err := strconv.Atoi(result)
	if err != nil {
		return def
	}

	return val
}

/**
* GetInt64: returns a variable as an int64
* @param name string, def int64
* @return int64 (def if it is empty or is not a number)
**/
func GetInt64(name string, def int64) int64 {
	result := GetStr(name, strconv.FormatInt(def, 10))
	val, err := strconv.ParseInt(result, 10, 64)
	if err != nil {
		return def
	}

	return val
}

/**
* GetFloat: returns a variable as a float64
* @param name string, def float64
* @return float64 (def if it is empty or is not a number)
**/
func GetFloat(name string, def float64) float64 {
	result := GetStr(name, strconv.FormatFloat(def, 'f', -1, 64))
	val, err := strconv.ParseFloat(result, 64)
	if err != nil {
		return def
	}

	return val
}

/**
* GetBool: returns a variable as a bool
* @param name string, def bool
* @return bool (def if it is empty or is not a boolean)
**/
func GetBool(name string, def bool) bool {
	result := GetStr(name, strconv.FormatBool(def))
	val, err := strconv.ParseBool(result)
	if err != nil {
		return def
	}

	return val
}

/**
* GetDuration: returns a variable as a duration; a number without unit is taken as seconds (30 = 30s)
* @param name string, def time.Duration
* @return time.Duration (def if it is empty or is not a duration)
**/
func GetDuration(name string, def time.Duration) time.Duration {
	result := strings.TrimSpace(GetStr(name, def.String()))
	if _, err := strconv.ParseFloat(result, 64); err == nil {
		result += "s"
	}

	val, err := time.ParseDuration(result)
	if err != nil {
		return def
	}

	return val
}

/**
* Str: returns a variable as a string
* @param name string
* @return string ("" if it is empty)
**/
func Str(name string) string {
	return GetStr(name, "")
}

/**
* Int: returns a variable as an int
* @param name string
* @return int (0 if it is empty or is not a number)
**/
func Int(name string) int {
	return GetInt(name, 0)
}

/**
* Int64: returns a variable as an int64
* @param name string
* @return int64 (0 if it is empty or is not a number)
**/
func Int64(name string) int64 {
	return GetInt64(name, 0)
}

/**
* Float: returns a variable as a float64
* @param name string
* @return float64 (0 if it is empty or is not a number)
**/
func Float(name string) float64 {
	return GetFloat(name, 0)
}

/**
* Bool: returns a variable as a bool
* @param name string
* @return bool (false if it is empty or is not a boolean)
**/
func Bool(name string) bool {
	return GetBool(name, false)
}
