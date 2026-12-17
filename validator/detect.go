package validator

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// maxDepth: how many levels of nested objects and lists NoSqlInjection and NoCode go through; deeper data is rejected
const maxDepth = 20

const (
	sqlName = "[\\p{L}\\p{N}_$@\"`\\[\\]]+(?:\\.[\\p{L}\\p{N}_$@\"`\\[\\]]+)*"
	// sqlEnd: what closes a statement: the end of the text, ; ) or a comment
	sqlEnd = `\s*(?:$|[;)#]|--)`
	// sqlColumn: a column of a select: *, a name, a call, a number or a text, with its alias
	sqlColumn = `(?:(?:` + sqlName + `\.)?\*|\w+\([^()]*\)|'[^']*'|` + sqlName + `)(?:\s+as\s+` + sqlName + `)?`
	sqlObject = `(?:table|database|schema|view|index|user|role|function|procedure|trigger|sequence|column)`
	sqlVerb   = `(?:select|insert|update|delete|drop|truncate|alter|create|grant|revoke|exec|execute|call|copy|declare|shutdown)`
	// sqlValue: a number or a quoted text, the last one maybe without its closing quote
	sqlValue = `(?:\d+|'[^']*'?|"[^"]*"?)`
)

// sqlPatterns: complete SQL statements and the ways to leave a quoted value; a loose word (select, drop) is not enough.
// They run on a text whose spaces and quotes are plain (see plainRune)
var sqlPatterns = compileAll(
	`\x00`,
	`\\'`,
	// comments that cut or split a statement
	`/\*.*?\*/`,
	`(?:^|[^-])--\s*$`,
	`['";]\s*(?:--|/\*)|\)(?:--|/\*)`,
	`['"]\s*#\s*$`,
	// after a quote: a comparison, another statement or a concatenation
	`['"][\s)]*(?:\b(?:or|and|xor)\b|\|\||&&)[^;]{0,80}?(?:[=<>]|--|\bis\s+(?:not\s+)?null\b|\blike\s*['"(]|\bin\s*\(|\bbetween\s+['"\d])`,
	`['"][\s)]*(?:\b(?:or|and|xor)\b|\|\||&&)\s*(?:not\s+)?['"(]?(?:\d+|true|false)['")]?\s*$`,
	`['"][\s)]*;\s*`+sqlVerb+`\b`,
	`['"][\s)]*\+\s*\(\s*select\b`,
	`['"]\s*\|\||\|\|\s*['"]`,
	`['"][\s)]*\b(?:order\s+by|group\s+by|having)\s`,
	`['"]\s*=\s*['"]`,
	// conditions that are always true or false: or 1=1, 5 or x=x
	`\b(?:or|and|xor|having|where)\b[\s(+!~-]*(?:not\s+)?`+sqlValue+`[\s)]*(?:=|<|>|!=|like\b)[\s(]*`+sqlValue,
	`^\s*-?\d+[\s)]+(?:or|and)\b(?:[^;]{0,80}?[=<>]|\s+true\s*$)`,
	`^\s*-?\d+[\s)]*;\s*`+sqlVerb+`\b`,
	// statements
	`union[\s(]*(?:\b(?:all|distinct)\b)?[\s(]*\bselect\b`,
	`\bselect\s+(?:(?:distinct|all|top\s+\d+)\s+)?`+sqlColumn+`(?:\s*,\s*`+sqlColumn+`)*\s+from\s+`+sqlName+
		`(?:`+sqlEnd+`|(?:\s+(?:as\s+)?`+sqlName+`)?\s+(?:where|limit|union|having|(?:order|group)\s+by|(?:(?:left|right|inner|full|cross)\s+(?:outer\s+)?)?join)\b)`,
	`\bselect\s+(?:`+sqlName+`\.)?\*\s*from\b`,
	`\bselect\s+(?:case\s+when\b|@@\w|\w+\(\s*\))`,
	`(?:[=<>,]|\b(?:in|exists|any|all))\s*\(\s*select\b`,
	`\b(?:insert|replace)\s+(?:ignore\s+)?into\s+`+sqlName+`\s*(?:\([^()]*\)\s*)?(?:values?\s*\(|select\b|default\s+values\b|set\s+`+sqlName+`\s*=)`,
	`\bupdate\s+(?:only\s+)?`+sqlName+`(?:\s+(?:as\s+)?`+sqlName+`)?\s+set\s+`+sqlName+`\s*=`,
	`\bdelete\s+from\s+`+sqlName+`(?:`+sqlEnd+`|(?:\s+(?:as\s+)?`+sqlName+`)?\s+(?:where|using|returning)\b)`,
	`\bdrop\s+`+sqlObject+`\s+(?:if\s+exists\s+)?`+sqlName+`(?:\s*,\s*`+sqlName+`)*(?:\s+(?:cascade|restrict))?`+sqlEnd,
	`\btruncate\s+table\s+`+sqlName,
	`\btruncate\s+`+sqlName+`\s*(?:;|--|\bcascade\b)`,
	`\balter\s+`+sqlObject+`\s+`+sqlName+`\s+(?:add|drop|rename|alter|modify|owner|set|with|password|identified|enable|disable)\b`,
	`\bcreate\s+(?:or\s+replace\s+)?(?:(?:temp|temporary|unique|materialized)\s+)?`+sqlObject+`\s+(?:if\s+not\s+exists\s+)?`+sqlName+
		`\s*(?:\(|;|--|\bas\s+(?:select\b|\$)|\b(?:with\s+)?(?:superuser\b|(?:encrypted\s+)?password\s*'|identified\s+by\b))`,
	`\bgrant\s+(?:all(?:\s+privileges)?|\w+(?:\s*,\s*\w+)*)\s+on\s+[^;]+?\sto\s`,
	`\brevoke\s+(?:all(?:\s+privileges)?|\w+(?:\s*,\s*\w+)*)\s+on\s+[^;]+?\sfrom\s`,
	`\bexec(?:ute)?\s+(?:immediate\s+'|(?:\w*\.){0,2}(?:xp|sp)_\w+)`,
	`;\s*shutdown\b`,
	// functions that wait, read files or describe the database
	`\b(?:pg_sleep(?:_for|_until)?|dbms_lock\.sleep|dbms_pipe\.receive_message|load_file|extractvalue|updatexml|pg_read_file)\s*\(`,
	`\bsleep\s*\(\s*[\d.]+\s*\)`,
	`\bbenchmark\s*\(\s*\d+\s*,`,
	`\bwaitfor\s+(?:delay|time)\b`,
	`\bxp_cmdshell\b`,
	`\binto\s+(?:out|dump)file\b`,
	`\bload\s+data\s+(?:local\s+)?infile\b`,
	`\bcopy\s+`+sqlName+`\s+(?:from|to)\s+(?:program\b|stdin\b|stdout\b|')`,
	`\b(?:information_schema|pg_catalog)\.\w`,
)

// shellCommand: programs that are only a command with an argument that looks like one (-rf, /etc/, ~, http://)
const shellCommand = `(?:rm|mv|cp|cat|ls|ps|kill|dd|chmod|chown|curl|wget|nc|ncat|ssh|scp|sh|bash|zsh|python3?|perl|ruby|node|php)`

// codePatterns: HTML, scripts, templates and commands of a console
var codePatterns = compileAll(
	`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`,
	// HTML: the tags that run or load something, even unclosed, the known ones, and the events of any
	`<\s*/?\s*(?:script|iframe|frame|object|embed|applet|svg|math|img|image|style|link|meta|base|form|input|button|video|audio|source|body|html|head|template|textarea|select|marquee)\b`,
	`</?(?:a|abbr|b|big|blockquote|br|center|code|dd|details|div|dl|dt|em|font|footer|h[1-6]|header|hr|i|label|li|main|nav|ol|option|p|pre|q|s|section|small|span|strike|strong|sub|sup|table|tbody|td|tfoot|th|thead|tr|u|ul)(?:\s*/?>|[\s/]+[\w-]+\s*=)`,
	`<[\w-]+[\s/][^<>]*\bon[a-z]+\s*=`,
	`["'\s/]on(?:click|dblclick|load|error|focus(?:in|out)?|blur|change|input|submit|toggle|mouse[a-z]+|pointer[a-z]+|key[a-z]+|animation[a-z]+)\s*=`,
	`<!--|<!doctype\b|<!\[cdata\[|<\?(?:php|xml|=)|<%`,
	// addresses that run code
	`\b(?:java|vb)script:\s*[^\s(=]*[(=%]`,
	`\b(?:java|vb)script:\S`,
	`\bdata:\s*text/html\b`,
	// templates
	`\{\{.*?\}\}|\{%.*?%\}|[$#]\{`,
	// JavaScript and other languages
	`\b(?:eval|exec|execSync|shell_exec|passthru|popen|alert|atob|setTimeout|setInterval|require|__import__)\(`,
	`\bdocument\.(?:cookie|write|location|domain|getElement|querySelector)|\bwindow\.(?:location|open)\b|\bos\.system\b|\bprocess\.env\b`,
	`\bfunction\b\s*\w*\s*\([^()]*\)\s*\{|\)\s*=>`,
	// commands
	"\\$\\(\\s*[^\\d\\s]|`[^`]+`",
	`&&|\|`,
	`(?:^|[^.])\.\.[/\\]`,
	`(?:^|[\s;&(])(?-i:`+shellCommand+`)\s+(?:-{1,2}[a-zA-Z0-9]|/[\w.]*(?:/|\s|$)|~|https?://)`,
	`[;&]\s*(?:whoami|uname|pwd|ifconfig|netstat|reboot|id\s*$|ls\s*$)`,
	`\bsudo\s+(?:`+shellCommand+`|su|apt|apt-get|yum|systemctl|reboot|shutdown)\b`,
	`\b(?:cmd(?:\.exe)?\s+/[ck]\b|powershell(?:\.exe)?\s+-)`,
	`/etc/(?:passwd|shadow|hosts)\b|/dev/(?:tcp|null)\b|/bin/(?:ba|z|da)?sh\b`,
)

/**
* compileAll: The expressions compiled once, without distinguishing upper from lower case and with . matching any line.
* @param patterns ...string
* @return []*regexp.Regexp
**/
func compileAll(patterns ...string) []*regexp.Regexp {
	result := make([]*regexp.Regexp, len(patterns))
	for i, pattern := range patterns {
		result[i] = regexp.MustCompile(`(?is)` + pattern)
	}
	return result
}

/**
* matchAny: Whether text matches one of the patterns.
* @param patterns []*regexp.Regexp, text string
* @return bool
**/
func matchAny(patterns []*regexp.Regexp, text string) bool {
	return slices.ContainsFunc(patterns, func(re *regexp.Regexp) bool { return re.MatchString(text) })
}

/**
* IsSQL: Whether text carries a complete SQL statement or a usual injection (' OR 1=1, '; DROP TABLE t, UNION SELECT,
* comments). One more layer: it does not replace passing the values as parameters.
* @param text string
* @return bool
**/
func IsSQL(text string) bool {
	return matchAny(sqlPatterns, strings.Map(plainRune, text))
}

/**
* plainRune: The character a database may read in place of r: ' ' for any space and the straight quote for a
* typographic one, which some engines convert.
* @param r rune
* @return rune
**/
func plainRune(r rune) rune {
	switch r {
	case '‘', '’', '′', '＇', '\u02b9', '\u02bb', '\u02bc', '\u02c8': // the last four count as letters in \p{L}
		return '\''
	case '“', '”', '″', '＂', '\u02ba':
		return '"'
	}
	if unicode.IsSpace(r) {
		return ' '
	}
	return r
}

/**
* IsCode: Whether text carries HTML, scripts, templates or console commands (<script, javascript:, {{x}}, $(x), `x`, &&,
* |, ../). One more layer: it does not replace escaping the HTML nor passing the arguments of a program apart.
* @param text string
* @return bool
**/
func IsCode(text string) bool {
	return matchAny(codePatterns, text)
}

/**
* NoSqlInjection: Reject a value that carries SQL (see IsSQL), also inside lists and objects, keys included.
* @return *Condition
**/
func (s *Condition) NoSqlInjection() *Condition {
	s.noSqlInjection = true
	return s
}

/**
* NoCode: Reject a value that carries code or commands (see IsCode), also inside lists and objects, keys included.
* @return *Condition
**/
func (s *Condition) NoCode() *Condition {
	s.noCode = true
	return s
}

/**
* validateSafe: Checks NoSqlInjection and NoCode on every text of the value.
* @param value any
* @return error
**/
func (s *Condition) validateSafe(value any) error {
	if !s.noSqlInjection && !s.noCode {
		return nil
	}
	return s.safeValue(reflect.ValueOf(value), 0)
}

/**
* safeValue: Checks the texts of the value, going into lists and objects. Numbers, booleans and dates carry no text and
* pass; what it can not check (too deep or of another type) is rejected.
* @param value reflect.Value, depth int
* @return error
**/
func (s *Condition) safeValue(value reflect.Value, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf(MSG_VALIDATOR_TOO_DEEP, s.name)
	}
	if !value.IsValid() || value.CanInt() || value.CanUint() || value.CanFloat() {
		return nil
	}
	if value.Type() == reflect.TypeFor[time.Time]() {
		return nil
	}
	if value.Type() == reflect.TypeFor[[]byte]() {
		return s.safeText(string(value.Bytes()))
	}

	switch value.Kind() {
	case reflect.Bool:
		return nil
	case reflect.String:
		return s.safeText(value.String())
	case reflect.Interface:
		return s.safeValue(value.Elem(), depth)
	case reflect.Slice, reflect.Array:
		for i := range value.Len() {
			if err := s.safeValue(value.Index(i), depth+1); err != nil {
				return err
			}
		}
		return nil
	case reflect.Map:
		return s.safeMap(value, depth)
	}
	return fmt.Errorf(MSG_VALIDATOR_INVALID_TYPE, s.name)
}

/**
* safeMap: Checks the keys and the values of an object, by order of key so the error is always the same.
* @param value reflect.Value, depth int
* @return error
**/
func (s *Condition) safeMap(value reflect.Value, depth int) error {
	keys := value.MapKeys()
	slices.SortFunc(keys, func(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) })
	for _, key := range keys {
		if err := s.safeValue(key, depth+1); err != nil {
			return err
		}
		if err := s.safeValue(value.MapIndex(key), depth+1); err != nil {
			return err
		}
	}
	return nil
}

/**
* safeText: Checks a text with the detectors the condition asks for.
* @param text string
* @return error
**/
func (s *Condition) safeText(text string) error {
	if s.noSqlInjection && IsSQL(text) {
		return fmt.Errorf(MSG_VALIDATOR_SQL_INJECTION, s.name)
	}
	if s.noCode && IsCode(text) {
		return fmt.Errorf(MSG_VALIDATOR_CODE, s.name)
	}
	return nil
}
