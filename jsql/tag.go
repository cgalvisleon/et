package jsql

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/request"
)

const (
	TAG_TIMEOUT      = 10   // seconds a consumption of a tag waits when its config has no timeout
	TAG_MAX_TIMEOUT  = 60   // the most seconds a tag may wait
	TAG_CONCURRENCY  = 8    // consumptions of tags a query runs at once
	TAG_RESPONSE_MAX = 2048 // bytes of the response a test keeps
	TAG_DETAIL_MAX   = 300  // bytes of the response in the error of a consumption
	TAG_AUTH         = "auth"
)

/**
* TagTest: The last test of a TAG column (Model.TestTag), kept with its definition.
**/
type TagTest struct {
	Values   et.Json   `json:"values,omitempty"`
	Ok       bool      `json:"ok"`
	Status   int       `json:"status"`
	Value    any       `json:"value"`
	Response string    `json:"response,omitempty"`
	Error    string    `json:"error,omitempty"`
	TestedAt time.Time `json:"tested_at"`
}

/**
* TagConfig: The REST consumption a TAG column takes its value from, built with the data of the row.
**/
type TagConfig struct {
	Method  string   `json:"method"`
	Url     string   `json:"url"`
	Params  et.Json  `json:"params,omitempty"`
	Headers et.Json  `json:"headers,omitempty"`
	Body    et.Json  `json:"body,omitempty"`
	Result  string   `json:"result,omitempty"`
	Timeout int      `json:"timeout,omitempty"`
	Default any      `json:"default,omitempty"`
	Test    *TagTest `json:"test,omitempty"`
}

/**
* queryTag: A TAG column a query returns.
**/
type queryTag struct {
	name   string
	config TagConfig
}

/**
* tagCall: The outcome of one consumption of a tag.
**/
type tagCall struct {
	method   string
	url      string
	status   int
	ok       bool
	value    any
	response string
	err      error
}

// tagMethods: the methods a tag may use
var tagMethods = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// tagVar: a {{name}} of a tag (spaces allowed: {{ name }})
var tagVar = regexp.MustCompile(`\{\{\s*([\w.-]+)\s*\}\}`)

// tagPath: the path of the value in the response (result.estado)
var tagPath = regexp.MustCompile(`^[\w-]+(\.[\w-]+)*$`)

/**
* normalizeTag: The config of a tag with its method in upper case and its timeout set, checked.
* @param name string, config TagConfig
* @return TagConfig, error
**/
func normalizeTag(name string, config TagConfig) (TagConfig, error) {
	config.Method = strings.ToUpper(strings.TrimSpace(config.Method))
	if config.Method == "" {
		config.Method = http.MethodGet
	}
	if !slices.Contains(tagMethods, config.Method) {
		return config, fmt.Errorf(MSG_TAG_METHOD_INVALID, name, config.Method)
	}

	config.Url = strings.TrimSpace(config.Url)
	lower := strings.ToLower(config.Url)
	starts := strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || tagVarAt(config.Url, 0)
	if !starts || strings.ContainsAny(config.Url, " \t\r\n") {
		return config, fmt.Errorf(MSG_TAG_URL_INVALID, name, config.Url)
	}

	config.Result = strings.TrimSpace(config.Result)
	if config.Result != "" && !tagPath.MatchString(config.Result) {
		return config, fmt.Errorf(MSG_TAG_RESULT_INVALID, name, config.Result)
	}

	if config.Timeout == 0 {
		config.Timeout = TAG_TIMEOUT
	}
	if config.Timeout < 1 || config.Timeout > TAG_MAX_TIMEOUT {
		return config, fmt.Errorf(MSG_TAG_TIMEOUT_INVALID, name, config.Timeout, TAG_MAX_TIMEOUT)
	}

	return config, nil
}

/**
* tagVarAt: Whether a {{name}} starts at the position pos of the text.
* @param text string, pos int
* @return bool
**/
func tagVarAt(text string, pos int) bool {
	loc := tagVar.FindStringIndex(text[pos:])
	return loc != nil && loc[0] == 0
}

/**
* tagVars: The names of the {{name}} of a value (a text, an object or a list, inside them too).
* @param value any
* @return []string
**/
func tagVars(value any) []string {
	result := []string{}
	switch current := value.(type) {
	case string:
		for _, match := range tagVar.FindAllStringSubmatch(current, -1) {
			result = append(result, match[1])
		}
	case et.Json:
		for _, item := range current {
			result = append(result, tagVars(item)...)
		}
	case map[string]any:
		for _, item := range current {
			result = append(result, tagVars(item)...)
		}
	case []any:
		for _, item := range current {
			result = append(result, tagVars(item)...)
		}
	case []et.Json:
		for _, item := range current {
			result = append(result, tagVars(item)...)
		}
	}
	return result
}

/**
* tagFields: The fields of the row a tag uses: the {{campo}} of its url (without the names of params), params, headers
* and body, not the {{auth.x}}.
* @param config TagConfig
* @return []string
**/
func tagFields(config TagConfig) []string {
	names := []string{}
	for _, name := range tagVars(config.Url) {
		if _, ok := config.Params[name]; !ok {
			names = append(names, name)
		}
	}
	names = append(names, tagVars(map[string]any(config.Params))...)
	names = append(names, tagVars(map[string]any(config.Headers))...)
	names = append(names, tagVars(map[string]any(config.Body))...)

	result := []string{}
	for _, name := range names {
		if isTagAuth(name) {
			continue
		}
		field := strings.Split(name, ".")[0]
		if !slices.Contains(result, field) {
			result = append(result, field)
		}
	}
	return result
}

/**
* isTagAuth: Whether a {{name}} is a value of the auth of the query ({{auth.Authorization}}).
* @param name string
* @return bool
**/
func isTagAuth(name string) bool {
	key, ok := strings.CutPrefix(name, TAG_AUTH+".")
	return ok && key != ""
}

/**
* tagOk: The config of a tag is valid and every {{campo}} it uses is a column or an attribute of the model.
* @param name string, config TagConfig
* @return TagConfig, error
**/
func (s *Model) tagOk(name string, config TagConfig) (TagConfig, error) {
	config, err := normalizeTag(name, config)
	if err != nil {
		return config, err
	}

	for _, field := range tagFields(config) {
		column, ok := s.getColumn(field)
		if !ok || field == name || (column.TypeColumn != COLUMN && column.TypeColumn != ATTRIB) {
			return config, fmt.Errorf(MSG_TAG_FIELD_NOT_FOUND, name, field)
		}
	}

	return config, nil
}

/**
* defineTag: Defines a TAG column: a value taken from a REST consumption built with the data of the row, not stored in
* the table. Its fields are checked here, so it goes after the fields it uses.
* @param name string, config TagConfig
* @return *Model, error
**/
func (s *Model) defineTag(name string, config TagConfig) (*Model, error) {
	config, err := s.tagOk(name, config)
	if err != nil {
		return s, err
	}

	column := s.defineColumn(name, TAG, et.ANY, nil)
	if column.TypeColumn != TAG {
		return s, fmt.Errorf(MSG_TAG_INVALID, name, "it is already a field of type "+column.TypeColumn.str())
	}
	s.setTagConfig(column, config)
	return s, nil
}

/**
* setTagConfig: Replaces a TAG column with a copy that has the config (copy on write: queries read the columns without
* locks).
* @param column *Column, config TagConfig
**/
func (s *Model) setTagConfig(column *Column, config TagConfig) {
	s.muDef.Lock()
	defer s.muDef.Unlock()
	idx := s.indexColumn(column.Name)
	if idx == -1 {
		return
	}
	updated := *s.Columns[idx]
	updated.Tag = &config
	columns := slices.Clone(s.Columns)
	columns[idx] = &updated
	s.Columns = columns
}

/**
* tagColumn: The TAG column of the model with that name.
* @param name string
* @return *Column, error
**/
func (s *Model) tagColumn(name string) (*Column, error) {
	idx := s.idxColumn(name)
	if idx == -1 || s.Columns[idx].TypeColumn != TAG || s.Columns[idx].Tag == nil {
		return nil, fmt.Errorf(MSG_TAG_NOT_FOUND, name, s.Name)
	}
	return s.Columns[idx], nil
}

/**
* testTag: Runs the consumption of a tag with test values and keeps the outcome in its Test.
* @param name string, values, auth et.Json
* @return et.Json, error
**/
func (s *Model) testTag(name string, values, auth et.Json) (et.Json, error) {
	column, err := s.tagColumn(name)
	if err != nil {
		return et.Json{}, err
	}

	config := *column.Tag
	call := runTag(context.Background(), name, config, values, auth)
	test := &TagTest{
		Values:   values,
		Ok:       call.ok,
		Status:   call.status,
		Value:    call.value,
		Response: call.response,
		TestedAt: time.Now(),
	}
	if call.err != nil {
		test.Error = call.err.Error()
	}
	config.Test = test
	s.setTagConfig(column, config)
	return call.toJson(), nil
}

/**
* testTagConfig: Runs the consumption of a tag config with test values, without keeping it.
* @param config TagConfig, values, auth et.Json
* @return et.Json, error
**/
func (s *Model) testTagConfig(config TagConfig, values, auth et.Json) (et.Json, error) {
	config, err := s.tagOk("test", config)
	if err != nil {
		return et.Json{}, err
	}
	return runTag(context.Background(), "test", config, values, auth).toJson(), nil
}

/**
* toJson: The outcome of a consumption as {method, url, status, ok, value, response, error}.
* @return et.Json
**/
func (s tagCall) toJson() et.Json {
	result := et.Json{
		"method":   s.method,
		"url":      s.url,
		"status":   s.status,
		"ok":       s.ok,
		"value":    s.value,
		"response": s.response,
		"error":    "",
	}
	if s.err != nil {
		result["error"] = s.err.Error()
	}
	return result
}

/**
* tagLookup: The value of a {{name}}: a value of auth ({{auth.x}}) or a field of the row (a path inside it, too).
* @param name string, values, auth et.Json
* @return any
**/
func tagLookup(name string, values, auth et.Json) any {
	if key, ok := strings.CutPrefix(name, TAG_AUTH+"."); ok && key != "" {
		if auth == nil {
			return nil
		}
		return auth[key]
	}
	return valueAt(values, strings.Split(name, "."))
}

/**
* tagText: A value as the text it puts in a template ("" for nil).
* @param value any
* @return string
**/
func tagText(value any) string {
	switch current := value.(type) {
	case bool:
		return strconv.FormatBool(current)
	case json.Number:
		return current.String()
	}
	return textOf(value)
}

/**
* renderTagValue: A value of params, headers or body with its {{name}} replaced; a text that is only one {{name}} takes
* the value as it is (a number stays a number).
* @param value any, values, auth et.Json
* @return any
**/
func renderTagValue(value any, values, auth et.Json) any {
	switch current := value.(type) {
	case string:
		if match := tagVar.FindStringSubmatchIndex(current); match != nil && match[0] == 0 && match[1] == len(current) {
			return tagLookup(current[match[2]:match[3]], values, auth)
		}
		return tagVar.ReplaceAllStringFunc(current, func(text string) string {
			return tagText(tagLookup(tagVar.FindStringSubmatch(text)[1], values, auth))
		})
	case et.Json:
		return renderTagObject(current, values, auth)
	case map[string]any:
		return renderTagObject(current, values, auth)
	case []any:
		result := make([]any, len(current))
		for i, item := range current {
			result[i] = renderTagValue(item, values, auth)
		}
		return result
	case []et.Json:
		result := make([]any, len(current))
		for i, item := range current {
			result[i] = renderTagObject(item, values, auth)
		}
		return result
	}
	return value
}

/**
* renderTagObject: An object with its {{name}} replaced (renderTagValue on each key).
* @param object map[string]any, values, auth et.Json
* @return et.Json
**/
func renderTagObject(object map[string]any, values, auth et.Json) et.Json {
	result := et.Json{}
	for key, item := range object {
		result[key] = renderTagValue(item, values, auth)
	}
	return result
}

/**
* tagUrl: The url of a tag for a row: each {{name}} takes its param (or the field, or auth), escaped as a path or as a
* query value by where it is; one at the start of the url (the base) goes as it is.
* @param config TagConfig, values, auth et.Json
* @return string
**/
func tagUrl(config TagConfig, values, auth et.Json) string {
	query := strings.Index(config.Url, "?")
	var result strings.Builder
	last := 0
	for _, match := range tagVar.FindAllStringSubmatchIndex(config.Url, -1) {
		result.WriteString(config.Url[last:match[0]])
		last = match[1]

		name := config.Url[match[2]:match[3]]
		var value any
		if param, ok := config.Params[name]; ok {
			value = renderTagValue(param, values, auth)
		} else {
			value = tagLookup(name, values, auth)
		}
		text := tagText(value)
		switch {
		case match[0] == 0:
		case query != -1 && match[0] > query:
			text = url.QueryEscape(text)
		default:
			text = url.PathEscape(text)
		}
		result.WriteString(text)
	}
	result.WriteString(config.Url[last:])
	return result.String()
}

/**
* cutText: A text cut to at most max bytes, without splitting a character.
* @param text string, max int
* @return string
**/
func cutText(text string, max int) string {
	if len(text) <= max {
		return text
	}
	text = text[:max]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

/**
* tagResult: The value at a path of the response (keys of objects, positions of lists); the whole response without path.
* @param name string, response any, path string
* @return any, error
**/
func tagResult(name string, response any, path string) (any, error) {
	if path == "" {
		return response, nil
	}
	value := response
	for _, key := range strings.Split(path, ".") {
		switch current := value.(type) {
		case map[string]any:
			item, ok := current[key]
			if !ok {
				return nil, fmt.Errorf(MSG_TAG_RESULT_NOT_FOUND, name, path)
			}
			value = item
		case []any:
			idx, err := strconv.Atoi(key)
			if err != nil || idx < 0 || idx >= len(current) {
				return nil, fmt.Errorf(MSG_TAG_RESULT_NOT_FOUND, name, path)
			}
			value = current[idx]
		default:
			return nil, fmt.Errorf(MSG_TAG_RESULT_NOT_FOUND, name, path)
		}
	}
	return value, nil
}

/**
* runTag: Runs the consumption of a tag for a row, with its timeout.
* @param ctx context.Context, name string, config TagConfig, values, auth et.Json
* @return tagCall
**/
func runTag(ctx context.Context, name string, config TagConfig, values, auth et.Json) tagCall {
	target := tagUrl(config, values, auth)
	base, _, _ := strings.Cut(target, "?")
	result := tagCall{method: config.Method, url: base}

	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		result.err = fmt.Errorf(MSG_TAG_URL_INVALID, name, base)
		return result
	}

	header := et.Json{}
	for key, item := range config.Headers {
		if text := tagText(renderTagValue(item, values, auth)); text != "" {
			header[key] = text
		}
	}
	var body et.Json
	if len(config.Body) > 0 {
		body = renderTagObject(config.Body, values, auth)
	}

	timeout := time.Duration(config.Timeout) * time.Second
	if timeout <= 0 {
		timeout = TAG_TIMEOUT * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, status := request.HttpWithContext(ctx, config.Method, target, header, body, nil, timeout, nil)
	result.status = status.Code
	data := []byte{}
	if res != nil {
		data = res.Data
	}
	result.response = cutText(string(data), TAG_RESPONSE_MAX)

	if !status.Ok {
		detail := status.Message
		if len(data) > 0 {
			detail = string(data)
		}
		result.err = fmt.Errorf(MSG_TAG_HTTP_FAILED, name, config.Method, base, status.Code, cutText(detail, TAG_DETAIL_MAX))
		return result
	}

	var response any
	if err := json.Unmarshal(data, &response); err != nil {
		if config.Result != "" {
			result.err = fmt.Errorf(MSG_TAG_RESPONSE_NOT_JSON, name)
			return result
		}
		response = strings.TrimSpace(string(data))
	}

	value, err := tagResult(name, response, config.Result)
	if err != nil {
		result.err = err
		return result
	}
	result.ok = true
	result.value = value
	return result
}

/**
* prepareTags: The TAG columns the query returns (only the ones named in selects) and the fields they use that the
* query does not bring: those are added to selects and removed from the rows afterwards. A where or an order by on a
* tag is an error. Only for a query of one model (no joins).
* @return error
**/
func (s *Query) prepareTags() error {
	// A query run again starts from what it was asked: without the fields added the last time
	s.Selects = slices.DeleteFunc(s.Selects, func(field string) bool { return slices.Contains(s.tagKeys, field) })
	s.tags = nil
	s.tagKeys = nil
	if len(s.Froms) != 1 || s.Froms[0].Model == nil || s.IsCount || s.IsExists {
		return nil
	}

	model := s.Froms[0].Model
	columns := slices.DeleteFunc(slices.Clone(model.Columns), func(column *Column) bool { return column.TypeColumn != TAG })
	if len(columns) == 0 {
		return nil
	}

	isTag := func(field string) bool {
		def, ok := et.ToField(field)
		return ok && slices.ContainsFunc(columns, func(column *Column) bool { return column.Name == def.Name })
	}
	for _, cond := range s.Conditions {
		if field, ok := cond.Field.Value.(string); ok && isTag(field) {
			return fmt.Errorf(MSG_TAG_NOT_FILTERABLE, field)
		}
	}
	for _, order := range s.OrdersBy {
		if isTag(order.Name) {
			return fmt.Errorf(MSG_TAG_NOT_FILTERABLE, order.Name)
		}
	}

	for _, column := range columns {
		if column.Tag == nil || !slices.Contains(s.Selects, column.Name) {
			continue
		}
		s.tags = append(s.tags, &queryTag{name: column.Name, config: *column.Tag})
		for _, field := range tagFields(*column.Tag) {
			if slices.Contains(s.Selects, field) || slices.Contains(s.tagKeys, field) {
				continue
			}
			s.Selects = append(s.Selects, field)
			s.tagKeys = append(s.tagKeys, field)
		}
	}
	if len(s.tags) == 0 {
		return nil
	}

	// Only tags and templates in selects would leave the SQL without fields: it brings the first column
	stored := slices.ContainsFunc(s.Selects, func(field string) bool {
		def, ok := et.ToField(field)
		if !ok {
			return true
		}
		column, ok := model.getColumn(def.Name)
		return !ok || (column.TypeColumn != TAG && column.TypeColumn != TEMPLATE)
	})
	if !stored {
		idx := slices.IndexFunc(model.Columns, func(column *Column) bool {
			return column.TypeColumn == COLUMN && column.Name != model.SourceField
		})
		if idx != -1 {
			s.Selects = append(s.Selects, model.Columns[idx].Name)
			s.tagKeys = append(s.tagKeys, model.Columns[idx].Name)
		}
	}

	return nil
}

/**
* setTags: Puts the value of each tag of the query in the rows, running the consumptions in parallel (at most
* TAG_CONCURRENCY at once); a consumption that fails gives the default of its config.
* @param items []et.Json
**/
func (s *Query) setTags(items []et.Json) {
	if len(s.tags) == 0 || len(items) == 0 {
		return
	}

	values := make([][]any, len(items))
	for i := range values {
		values[i] = make([]any, len(s.tags))
	}
	sem := make(chan struct{}, TAG_CONCURRENCY)
	var wg sync.WaitGroup
	for i, item := range items {
		for j, tag := range s.tags {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer func() {
					<-sem
					wg.Done()
				}()
				call := runTag(context.Background(), tag.name, tag.config, item, s.auth)
				if call.err != nil {
					logs.Errorf("%v", call.err)
					values[i][j] = tag.config.Default
					return
				}
				values[i][j] = call.value
			}()
		}
	}
	wg.Wait()

	for i, item := range items {
		for j, tag := range s.tags {
			item[tag.name] = values[i][j]
		}
	}
}

/**
* removeTagKeys: Removes from a row the fields added only for its tags.
* @param item et.Json
**/
func (s *Query) removeTagKeys(item et.Json) {
	for _, key := range s.tagKeys {
		delete(item, key)
	}
}

/**
* setAuth: Sets the values the tags of the query use as {{auth.x}} (the token of who asks); nothing is sent without it.
* @param auth et.Json
* @return *Query
**/
func (s *Query) setAuth(auth et.Json) *Query {
	s.auth = auth
	return s
}
