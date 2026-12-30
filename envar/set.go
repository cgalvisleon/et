package envar

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

/**
* setEnvar: sets a variable in the environment and in memory; the name is kept in uppercase
* @param name string, value interface{}
* @return void
**/
func setEnvar(name string, value interface{}) {
	name = strings.ToUpper(name)
	val := fmt.Sprintf("%v", value)
	os.Setenv(name, val)
	config.setValue(name, value)
}

/**
* SetStrByArg: sets the variable name with the flag arg, only if the flag came in the command line
* @param arg, name, def string
* @return string (def without the flag)
**/
func SetStrByArg(arg, name, def string) string {
	val, ok := ArgStr(arg, def)
	if ok {
		setEnvar(name, val)
	}

	return val
}

/**
* SetIntByArg: sets the variable name with the int of the flag arg, only if it came in the command line
* @param arg, name string, def int
* @return int (def without a valid flag)
**/
func SetIntByArg(arg, name string, def int) int {
	val, ok := ArgInt(arg, def)
	if ok {
		setEnvar(name, strconv.Itoa(val))
	}

	return val
}

/**
* SetInt64ByArg: sets the variable name with the int64 of the flag arg, only if it came in the command line
* @param arg, name string, def int64
* @return int64 (def without a valid flag)
**/
func SetInt64ByArg(arg, name string, def int64) int64 {
	val, ok := ArgInt64(arg, def)
	if ok {
		setEnvar(name, strconv.FormatInt(val, 10))
	}

	return val
}

/**
* SetBoolByArg: sets the variable name with the bool of the flag arg, only if it came in the command line
* @param arg, name string, def bool
* @return bool (def without a valid flag)
**/
func SetBoolByArg(arg, name string, def bool) bool {
	val, ok := ArgBool(arg, def)
	if ok {
		setEnvar(name, strconv.FormatBool(val))
	}

	return val
}

/**
* Set: sets a variable, stored as text
* @param name string, value interface{}
* @return interface{} (the same value)
**/
func Set(name string, value interface{}) interface{} {
	s := fmt.Sprintf("%v", value)
	setEnvar(name, s)
	return value
}

/**
* SetStr: sets a string variable
* @param name, value string
* @return string (the same value)
**/
func SetStr(name string, value string) string {
	Set(name, value)
	return value
}

/**
* SetInt: sets an int variable
* @param name string, value int
* @return int (the same value)
**/
func SetInt(name string, value int) int {
	Set(name, value)
	return value
}

/**
* SetInt64: sets an int64 variable
* @param name string, value int64
* @return int64 (the same value)
**/
func SetInt64(name string, value int64) int64 {
	Set(name, value)
	return value
}

/**
* SetNumber: sets a float64 variable
* @param name string, value float64
* @return float64 (the same value)
**/
func SetNumber(name string, value float64) float64 {
	Set(name, value)
	return value
}

/**
* SetBool: sets a bool variable
* @param name string, value bool
* @return bool (the same value)
**/
func SetBool(name string, value bool) bool {
	Set(name, value)
	return value
}
