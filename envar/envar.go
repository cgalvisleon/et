package envar

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"

	_ "github.com/joho/godotenv/autoload"
)

/**
* Config: keeps in memory the variables already read or set; mu guards it because every request may read it
**/
type Config struct {
	values   map[string]interface{}
	mu       sync.RWMutex
	isLoaded bool
}

var config *Config

func init() {
	config = &Config{
		values: make(map[string]interface{}),
		mu:     sync.RWMutex{},
	}
}

/**
* getValue: returns a value kept in memory
* @param name string
* @return interface{}, bool (false if it is not in memory)
**/
func (s *Config) getValue(name string) (interface{}, bool) {
	s.mu.RLock()
	result, exists := s.values[name]
	s.mu.RUnlock()
	return result, exists
}

/**
* setValue: keeps a value in memory, replacing the previous one
* @param name string, value interface{}
* @return void
**/
func (s *Config) setValue(name string, value interface{}) {
	s.mu.Lock()
	s.values[name] = value
	s.mu.Unlock()
}

/**
* load: replaces all the values in memory with a copy of the given ones, with their names in uppercase
* @param values map[string]interface{}
* @return void
**/
func (s *Config) load(values map[string]interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values = make(map[string]interface{}, len(values))
	for k, v := range values {
		s.values[strings.ToUpper(k)] = v
	}
	s.isLoaded = true
}

/**
* Load: replaces the values of the package config with the given ones
* @param values map[string]interface{}
* @return error (if the config was not created)
**/
func Load(values map[string]interface{}) error {
	if config == nil {
		return errors.New(MSG_CONFIG_NOT_LOAD)
	}

	config.load(values)
	return nil
}

/**
* List: returns a copy of the values in memory, secrets included
* @return map[string]interface{}, error (if the config was not created)
**/
func List() (map[string]interface{}, error) {
	if config == nil {
		return map[string]interface{}{}, errors.New(MSG_CONFIG_NOT_LOAD)
	}

	config.mu.RLock()
	defer config.mu.RUnlock()
	return maps.Clone(config.values), nil
}

/**
* Validate: checks that all the given variables have a value
* @param keys []string
* @return error (names the first one without value)
**/
func Validate(keys []string) error {
	for _, key := range keys {
		if GetStr(key, "") == "" {
			return fmt.Errorf(MSG_ATRIB_REQUIRED, key)
		}
	}

	return nil
}
