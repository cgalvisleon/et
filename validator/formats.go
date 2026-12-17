package validator

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cgalvisleon/et/utility"
)

const (
	domainLabel = `[a-zA-Z0-9](?:[a-zA-Z0-9-]*[a-zA-Z0-9])?`
	emailWord   = `[a-zA-Z0-9_%+-]+`
	identifier  = `[A-Za-z_][A-Za-z0-9_]{0,62}`
)

var (
	emailPattern      = regexp.MustCompile(`^` + emailWord + `(?:\.` + emailWord + `)*@(?:` + domainLabel + `\.)+[a-zA-Z]{2,}$`)
	mobilePattern     = regexp.MustCompile(`^(?:\+57)?3[0-9]{9}$`)
	foreignPattern    = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	textPattern       = regexp.MustCompile(`^(?:[\p{L}\p{M}\p{N}\p{Zs}\t\r\n.,:;¿?¡!()'"‘’“”_/@#%&+*°–—…-]|\$\p{Zs}?[0-9])*$`)
	urlPattern        = regexp.MustCompile("^(?i:https?)://[^\\p{Z}\\p{C}<>\"`\\\\]+$")
	hostPattern       = regexp.MustCompile(`^[\p{L}\p{M}0-9_-]+(?:\.[\p{L}\p{M}0-9_-]+)*\.?$`)
	slugPattern       = regexp.MustCompile(`^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)
	identifierPattern = regexp.MustCompile(`^` + identifier + `$`)
	tableNamePattern  = regexp.MustCompile(`^(?:` + identifier + `\.)?` + identifier + `$`)
)

// format: a condition on the whole text of a field. key is its name in ByJson; message points to its MSG_ variable,
// whose text depends on LANG
type format struct {
	key     string
	valid   func(text string) bool
	message *string
}

// formats: every format of a field, in the order they are checked
var formats = []format{
	{"is_mobile", validMobile, &MSG_VALIDATOR_MOBILE},
	{"is_name", utility.ValidName, &MSG_VALIDATOR_NAME},
	{"is_text", validText, &MSG_VALIDATOR_TEXT},
	{"is_url", validUrl, &MSG_VALIDATOR_URL},
	{"is_uuid", utility.ValidUUID, &MSG_VALIDATOR_UUID},
	{"is_date", validDate, &MSG_VALIDATOR_DATE},
	{"is_slug", slugPattern.MatchString, &MSG_VALIDATOR_SLUG},
	{"is_identifier", identifierPattern.MatchString, &MSG_VALIDATOR_IDENTIFIER},
	{"is_table_name", tableNamePattern.MatchString, &MSG_VALIDATOR_TABLE_NAME},
}

/**
* isFormat: Whether key is the name of a format.
* @param key string
* @return bool
**/
func isFormat(key string) bool {
	return slices.ContainsFunc(formats, func(f format) bool { return f.key == key })
}

/**
* setFormat: Turns on the format named key.
* @param key string
* @return *Condition
**/
func (s *Condition) setFormat(key string) *Condition {
	if s.formats == nil {
		s.formats = map[string]bool{}
	}
	s.formats[key] = true
	return s
}

/**
* IsMobile: Require a mobile number without spaces: a Colombian one (3 and 9 digits, +57 optional) or one of another
* country (+ and 8 to 15 digits; only its length is checked).
* @return *Condition
**/
func (s *Condition) IsMobile() *Condition {
	return s.setFormat("is_mobile")
}

/**
* IsName: Require a person's name: letters of any language, spaces, ' ‘ ’ - and . with at least one letter. It does not look
* for SQL (x' -- is made of those characters): add NoSqlInjection if the value may reach a query.
* @return *Condition
**/
func (s *Condition) IsName() *Condition {
	return s.setFormat("is_name")
}

/**
* IsText: Require a plain text: letters, numbers, spaces, . , : ; ¿ ? ¡ ! ( ) ' " ‘ ’ “ ” - – — … _ / @ # % & + * ° and $
* before a number ($50, $ 50), without what IsSQL and IsCode detect.
* @return *Condition
**/
func (s *Condition) IsText() *Condition {
	return s.setFormat("is_text")
}

/**
* IsUrl: Require an absolute http or https address with a host.
* @return *Condition
**/
func (s *Condition) IsUrl() *Condition {
	return s.setFormat("is_url")
}

/**
* IsUuid: Require a UUID written with hyphens, of any version.
* @return *Condition
**/
func (s *Condition) IsUuid() *Condition {
	return s.setFormat("is_uuid")
}

/**
* IsDate: Require a date that exists, as 2006-01-02 or with time and zone (RFC 3339: 2006-01-02T15:04:05Z).
* @return *Condition
**/
func (s *Condition) IsDate() *Condition {
	return s.setFormat("is_date")
}

/**
* IsSlug: Require a short code: lowercase letters without accents and digits, in words joined by one - or _.
* @return *Condition
**/
func (s *Condition) IsSlug() *Condition {
	return s.setFormat("is_slug")
}

/**
* IsIdentifier: Require the name of a schema, table or column: letters without accents, digits and _, up to 63
* characters, not starting with a digit.
* @return *Condition
**/
func (s *Condition) IsIdentifier() *Condition {
	return s.setFormat("is_identifier")
}

/**
* IsTableName: IsIdentifier that also accepts schema.table.
* @return *Condition
**/
func (s *Condition) IsTableName() *Condition {
	return s.setFormat("is_table_name")
}

/**
* validateFormats: Checks the formats of the field on the value, or on each item of a list.
* @param value any
* @return error
**/
func (s *Condition) validateFormats(value any) error {
	if len(s.formats) == 0 {
		return nil
	}

	for _, item := range itemsOf(value) {
		if err := s.validateFormatsItem(item); err != nil {
			return err
		}
	}
	return nil
}

/**
* validateFormatsItem: Checks the formats on one value: an empty one only fails if the field is required or not empty,
* and one that is not a text always fails.
* @param item any
* @return error
**/
func (s *Condition) validateFormatsItem(item any) error {
	text, isText := item.(string)
	isBlank := s.notEmpty && isText && strings.TrimSpace(text) == ""
	if item == nil || item == "" || isBlank {
		if s.required || s.notEmpty {
			return fmt.Errorf(MSG_VALIDATOR_NOT_EMPTY, s.name)
		}
		return nil
	}

	for _, f := range formats {
		if s.formats[f.key] && (!isText || !f.valid(text)) {
			return fmt.Errorf(*f.message, s.name)
		}
	}
	return nil
}

/**
* validMobile: Whether text is a mobile number (see IsMobile); a +57 must follow the Colombian rule.
* @param text string
* @return bool
**/
func validMobile(text string) bool {
	if mobilePattern.MatchString(text) {
		return true
	}
	return foreignPattern.MatchString(text) && !strings.HasPrefix(text, "+57")
}

/**
* validText: Whether text only has the allowed characters and carries no SQL, code nor commands.
* @param text string
* @return bool
**/
func validText(text string) bool {
	return textPattern.MatchString(text) && !IsSQL(text) && !IsCode(text)
}

/**
* validUrl: Whether text is an http or https address whose host is a name or an IP.
* @param text string
* @return bool
**/
func validUrl(text string) bool {
	if !urlPattern.MatchString(text) {
		return false
	}
	address, err := url.Parse(text)
	if err != nil {
		return false
	}
	host := address.Hostname()
	return net.ParseIP(host) != nil || hostPattern.MatchString(host)
}

/**
* validDate: Whether text is a date that exists, alone or with time and zone.
* @param text string
* @return bool
**/
func validDate(text string) bool {
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		if _, err := time.Parse(layout, text); err == nil {
			return true
		}
	}
	return false
}
