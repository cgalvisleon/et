package senders

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/cgalvisleon/et/et"
)

// Plantillas de WhatsApp en Gupshup (core-studio F-79, 2026-12-19): la API de plantillas por app con la llave de la
// cuenta (encabezado apikey): crear POST {base_url}/wa/app/{app_id}/template (form-encoded), listar GET
// {base_url}/wa/app/{app_id}/template y borrar DELETE {base_url}/wa/app/{app_id}/template/{elementName}. Fuente:
// docs.gupshup.io «Apply For Templates» (legacy desde 2025-01-31); la ruta partner (partner.gupshup.io) usa otro token y
// no se usa. Las plantillas son de la app: el número del remitente no se usa

// gupshupElementMax: el largo máximo del nombre (elementName) de una plantilla en Gupshup
const gupshupElementMax = 180

var (
	// gupshupElementRe: lo que no cabe en el nombre de una plantilla de Gupshup
	gupshupElementRe = regexp.MustCompile(`[^a-z0-9_]+`)
	// gupshupPlaceholderRe: un {{n}} de un texto de plantilla
	gupshupPlaceholderRe = regexp.MustCompile(`\{\{(\d+)\}\}`)
)

/**
* gupshupElementOf: El nombre de una plantilla en Gupshup: en minúsculas, lo que no es letra, dígito o _ como _, hasta 180
* @param name string
* @return string
**/
func gupshupElementOf(name string) string {
	result := gupshupElementRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(name)), "_")
	if len(result) > gupshupElementMax {
		result = result[:gupshupElementMax]
	}

	return result
}

/**
* gupshupExampleOf: El texto con cada {{n}} reemplazado por su ejemplo (examples[n-1]); sin ejemplo queda tal cual
* @param text string, examples []string
* @return string
**/
func gupshupExampleOf(text string, examples []string) string {
	return gupshupPlaceholderRe.ReplaceAllStringFunc(text, func(match string) string {
		n, err := strconv.Atoi(gupshupPlaceholderRe.FindStringSubmatch(match)[1])
		if err != nil || n < 1 || n > len(examples) {
			return match
		}
		return examples[n-1]
	})
}

/**
* gupshupAuthContent: El cuerpo de una plantilla AUTHENTICATION (Meta lo fija; Gupshup pide content y example) según el idioma
* @param language string
* @return string
**/
func gupshupAuthContent(language string) string {
	if strings.HasPrefix(language, "es") {
		return "{{1}} es tu código de verificación."
	}
	if strings.HasPrefix(language, "pt") {
		return "{{1}} é o seu código de verificação."
	}
	return "{{1}} is your verification code."
}

/**
* gupshupButtonsOf: Los botones de la estructura (forma de Infobip) como los pide Gupshup: QUICK_REPLY {type, text}, URL {type, text, url, example?},
* PHONE_NUMBER {type, text, phone_number} y el de un código (otpType) como OTP {type, otp_type, text}
* @param structure et.Json
* @return []et.Json
**/
func gupshupButtonsOf(structure et.Json) []et.Json {
	result := []et.Json{}
	for _, button := range structure.ArrayJson("buttons") {
		if otpType := button.Str("otpType"); otpType != "" {
			result = append(result, et.Json{"type": "OTP", "otp_type": otpType, "text": cmp.Or(button.Str("text"), "Copy code")})
			continue
		}

		kind := cmp.Or(button.Str("type"), "QUICK_REPLY")
		value := et.Json{"type": kind, "text": button.Str("text")}
		switch kind {
		case "URL":
			value["url"] = button.Str("url")
			if example := button.Str("urlExample"); example != "" {
				value["example"] = []string{example}
			}
		case "PHONE_NUMBER":
			value["phone_number"] = cmp.Or(button.Str("phoneNumber"), button.Str("phone_number"))
		}
		result = append(result, value)
	}

	return result
}

/**
* gupshupTemplateForm: El formulario de crear una plantilla en Gupshup desde la plantilla (estructura con la forma de Infobip)
* @param template WhatsAppTemplate
* @return url.Values, error
**/
func gupshupTemplateForm(template WhatsAppTemplate) (url.Values, error) {
	element := gupshupElementOf(template.Name)
	language := cmp.Or(template.Language, "es")
	category := cmp.Or(strings.ToUpper(template.Category), "UTILITY")
	structure := template.Structure

	form := url.Values{}
	form.Set("elementName", element)
	form.Set("languageCode", language)
	form.Set("category", category)
	form.Set("templateType", "TEXT")
	form.Set("vertical", element)
	form.Set("enableSample", "false")
	form.Set("allowTemplateCategoryChange", "false")

	if isAuthStructure(structure) {
		content := gupshupAuthContent(language)
		form.Set("content", content)
		form.Set("example", gupshupExampleOf(content, []string{"123456"}))
		form.Set("addSecurityRecommendation", strconv.FormatBool(structure.Json("body").Bool("addSecurityRecommendation")))
		if minutes := structure.Json("footer").Int("codeExpirationMinutes"); minutes > 0 {
			form.Set("codeExpirationMinutes", strconv.Itoa(minutes))
		}
	} else {
		body := structure.Json("body")
		content := body.Str("text")
		form.Set("content", content)
		form.Set("example", gupshupExampleOf(content, body.ArrayStr("examples")))

		if header := structure.Json("header"); header.Str("text") != "" {
			form.Set("header", header.Str("text"))
			if example := header.Str("example"); example != "" {
				form.Set("exampleHeader", gupshupExampleOf(header.Str("text"), []string{example}))
			}
		}
		if footer := structure.Json("footer").Str("text"); footer != "" {
			form.Set("footer", footer)
		}
	}

	if buttons := gupshupButtonsOf(structure); len(buttons) > 0 {
		raw, err := json.Marshal(buttons)
		if err != nil {
			return nil, err
		}
		form.Set("buttons", string(raw))
	}

	return form, nil
}

/**
* gupshupStateOf: Una plantilla de la respuesta de Gupshup {id, elementName, languageCode, category, status, quality?, reason?} como TemplateState; lo
* que falta sale de la plantilla (y status PENDING); status y quality en mayúsculas
* @param item et.Json, template WhatsAppTemplate
* @return TemplateState
**/
func gupshupStateOf(item et.Json, template WhatsAppTemplate) TemplateState {
	output := et.Json{}
	for key, from := range map[string]string{"id": "id", "name": "elementName", "language": "languageCode", "category": "category"} {
		if value := item.Str(from); value != "" {
			output[key] = value
		}
	}
	if status := strings.ToUpper(item.Str("status")); status != "" {
		output["status"] = status
	}
	if quality := strings.ToUpper(item.Str("quality")); quality != "" {
		output["quality"] = quality
	}

	result := stateOf(output, template)
	result.Category = strings.ToUpper(result.Category)
	result.Reason = cmp.Or(item.Str("reason"), item.Str("rejectedReason"))
	return result
}

/**
* templatesPath: La ruta de las plantillas de la app en Gupshup; sin app_id → MSG_GUPSHUP_APP_ID
* @return string, error
**/
func (s *Gupshup) templatesPath() (string, error) {
	if s.AppId == "" {
		return "", errors.New(MSG_GUPSHUP_APP_ID)
	}

	return "/wa/app/" + url.PathEscape(s.AppId) + "/template", nil
}

/**
* fetch: Una petición a la API de plantillas de Gupshup con apikey (form-encoded si lleva form); un estado HTTP de error, una respuesta que no es JSON o
* status error → MSG_GUPSHUP_STATUS con su message (o lo que respondió). Un cuerpo vacío es {}
* @param method, path string, form url.Values
* @return et.Json, error
**/
func (s *Gupshup) fetch(method, path string, form url.Values) (et.Json, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, s.BaseUrl+path, body)
	if err != nil {
		return et.Json{}, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("apikey", s.ApiKey)

	res, err := s.client.Do(req)
	if err != nil {
		return et.Json{}, err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return et.Json{}, err
	}

	text := strings.TrimSpace(string(raw))
	output := et.Json{}
	if text != "" {
		if err := json.Unmarshal(raw, &output); err != nil {
			return et.Json{}, fmt.Errorf(MSG_GUPSHUP_STATUS, res.StatusCode, text)
		}
	}
	if res.StatusCode >= http.StatusBadRequest || strings.EqualFold(output.Str("status"), "error") {
		return et.Json{}, fmt.Errorf(MSG_GUPSHUP_STATUS, res.StatusCode, cmp.Or(output.Str("message"), text))
	}

	return output, nil
}

/**
* PublishWhatsAppTemplate: POST /wa/app/{app_id}/template con la plantilla; responde su id y estado. Gupshup no edita una plantilla por esta API: con el
* id del proveedor → MSG_GUPSHUP_TEMPLATE_EDIT. sender no se usa (las plantillas son de la app)
* @param sender string, template WhatsAppTemplate
* @return TemplateState, error
**/
func (s *Gupshup) PublishWhatsAppTemplate(sender string, template WhatsAppTemplate) (TemplateState, error) {
	path, err := s.templatesPath()
	if err != nil {
		return TemplateState{}, err
	}

	if template.Id != "" {
		return TemplateState{}, fmt.Errorf(MSG_GUPSHUP_TEMPLATE_EDIT, template.Name, template.Id)
	}

	form, err := gupshupTemplateForm(template)
	if err != nil {
		return TemplateState{}, err
	}

	output, err := s.fetch(http.MethodPost, path, form)
	if err != nil {
		return TemplateState{}, err
	}

	item := output.Json("template")
	if len(item) == 0 {
		item = output
	}
	return gupshupStateOf(item, template), nil
}

/**
* WhatsAppTemplateState: GET /wa/app/{app_id}/template y la de ese nombre (elementName) e idioma (languageCode; vacío, cualquiera); false si no está
* @param sender, name, language string
* @return TemplateState, bool, error
**/
func (s *Gupshup) WhatsAppTemplateState(sender, name, language string) (TemplateState, bool, error) {
	path, err := s.templatesPath()
	if err != nil {
		return TemplateState{}, false, err
	}

	output, err := s.fetch(http.MethodGet, path, nil)
	if err != nil {
		return TemplateState{}, false, err
	}

	element := gupshupElementOf(name)
	for _, item := range output.ArrayJson("templates") {
		if item.Str("elementName") != element {
			continue
		}
		if language != "" && item.Str("languageCode") != "" && item.Str("languageCode") != language {
			continue
		}
		return gupshupStateOf(item, WhatsAppTemplate{Name: element, Language: language}), true, nil
	}

	return TemplateState{}, false, nil
}

/**
* DeleteWhatsAppTemplate: DELETE /wa/app/{app_id}/template/{elementName}
* @param sender, name string
* @return error
**/
func (s *Gupshup) DeleteWhatsAppTemplate(sender, name string) error {
	path, err := s.templatesPath()
	if err != nil {
		return err
	}

	_, err = s.fetch(http.MethodDelete, path+"/"+url.PathEscape(gupshupElementOf(name)), nil)
	return err
}
