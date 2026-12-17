package validator

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/cgalvisleon/et/et"
)

// conditionKeys: the keys a field's condition accepts in ByJson (the Condition methods in snake_case), plus those of formats
var conditionKeys = []string{"required", "not_empty", "is_letters", "is_numbers", "is_special_characters", "is_email", "is_phone",
	"min", "max", "min_length", "max_length", "pattern", "values", "no_sql_injection", "no_code"}

/**
* ByJson: Define the validator from a json: {not_empty, strict, fields: {name: {required, not_empty, is_email, is_mobile, min, max, min_length, max_length, pattern, values, no_code…}}}
* @param params et.Json
* @return *Validator, error
**/
func (s *Validator) ByJson(params et.Json) (*Validator, error) {
	if params.Bool("not_empty") {
		s.NotEmpty()
	}
	if params.Bool("strict") {
		s.Strict()
	}

	fields := params.Json("fields")
	for _, name := range sortedKeys(fields) {
		def := fields.Json(name)
		for _, key := range sortedKeys(def) {
			if !slices.Contains(conditionKeys, key) && !isFormat(key) {
				return nil, fmt.Errorf(MSG_VALIDATOR_UNKNOWN_CONDITION, name, key)
			}
		}

		pattern := def.Str("pattern")
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf(MSG_VALIDATOR_INVALID_PATTERN, name, pattern)
		}

		condition := s.Field(name)
		condition.required = def.Bool("required")
		condition.notEmpty = def.Bool("not_empty")
		condition.isLetters = def.Bool("is_letters")
		condition.isNumbers = def.Bool("is_numbers")
		condition.isSpecialCharacters = def.Bool("is_special_characters")
		condition.isEmail = def.Bool("is_email")
		condition.isPhone = def.Bool("is_phone")
		for _, f := range formats {
			if def.Bool(f.key) {
				condition.setFormat(f.key)
			}
		}
		condition.noSqlInjection = def.Bool("no_sql_injection")
		condition.noCode = def.Bool("no_code")
		if def.IsExist("min") {
			condition.Min(def.Num("min"))
		}
		if def.IsExist("max") {
			condition.Max(def.Num("max"))
		}
		condition.minLength = def.Int("min_length")
		condition.maxLength = def.Int("max_length")
		if pattern != "" {
			condition.Pattern(pattern)
		}
		condition.values = def.Array("values")
	}

	return s, nil
}

/**
* ToJson: The validator as the json ByJson reads (only the conditions that are set)
* @return et.Json
**/
func (s *Validator) ToJson() et.Json {
	fields := et.Json{}
	for name, field := range s.Fields {
		fields[name] = field.Condition.ToJson()
	}

	result := et.Json{"fields": fields}
	if s.notEmpty {
		result["not_empty"] = true
	}
	if s.strict {
		result["strict"] = true
	}

	return result
}

/**
* ToJson: The condition as json (only what is set)
* @return et.Json
**/
func (s *Condition) ToJson() et.Json {
	result := et.Json{}
	flags := map[string]bool{
		"required":              s.required,
		"not_empty":             s.notEmpty,
		"is_letters":            s.isLetters,
		"is_numbers":            s.isNumbers,
		"is_special_characters": s.isSpecialCharacters,
		"is_email":              s.isEmail,
		"is_phone":              s.isPhone,
		"no_sql_injection":      s.noSqlInjection,
		"no_code":               s.noCode,
	}
	for key, on := range flags {
		if on {
			result[key] = true
		}
	}
	for key := range s.formats {
		result[key] = true
	}

	if s.hasMin {
		result["min"] = s.min
	}
	if s.hasMax {
		result["max"] = s.max
	}
	if s.minLength != 0 {
		result["min_length"] = s.minLength
	}
	if s.maxLength != 0 {
		result["max_length"] = s.maxLength
	}
	if s.pattern != "" {
		result["pattern"] = s.pattern
	}
	if len(s.values) > 0 {
		result["values"] = s.values
	}

	return result
}
