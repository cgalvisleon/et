package senders

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
)

// Gupshup (core-studio F-79, 2026-12-19): un proveedor solo de WhatsApp por la API de Gupshup (https://api.gupshup.io,
// encabezado apikey, cuerpos form-encoded). Sus parámetros (config.fields del kind gupshup): api_key (la llave de la
// cuenta), app_name (el nombre de la app en Gupshup, src.name), source (el número que envía, con indicativo y sin «+») y
// base_url (opcional, para las pruebas) y app_id (el id de la app en Gupshup: solo para las plantillas). Las plantillas se
// envían por su id (WhatsApp.TemplateId); con app_id se publican, consultan y borran por su API de plantillas por app
// (TemplateManager, gupshup_templates.go)

// gupshupUrl: la API de Gupshup
const gupshupUrl = "https://api.gupshup.io"

// gupshupTimeout: lo que se espera a Gupshup en un envío
const gupshupTimeout = 30 * time.Second

// gupshupMedia: el tipo de WhatsApp → el de Gupshup y el campo de su url
var gupshupMedia = map[string][2]string{
	"image":    {"image", "originalUrl"},
	"document": {"file", "url"},
	"audio":    {"audio", "url"},
	"video":    {"video", "url"},
}

// Gupshup: el sender de Gupshup
type Gupshup struct {
	BaseUrl string
	ApiKey  string
	AppName string
	AppId   string
	Source  string
	client  *http.Client
}

/**
* NewGupshup: El sender de Gupshup con sus parámetros: api_key, app_name y source obligatorios, base_url opcional y app_id (solo para las plantillas)
* @param params et.Json
* @return Sender, error
**/
func NewGupshup(params et.Json) (Sender, error) {
	result := &Gupshup{
		BaseUrl: strings.TrimSuffix(cmp.Or(params.TrimString("base_url"), gupshupUrl), "/"),
		ApiKey:  params.TrimString("api_key"),
		AppName: params.TrimString("app_name"),
		AppId:   params.TrimString("app_id"),
		Source:  strings.TrimPrefix(params.TrimString("source"), "+"),
		client:  &http.Client{Timeout: gupshupTimeout},
	}
	if result.ApiKey == "" || result.AppName == "" || result.Source == "" {
		return nil, errors.New(MSG_GUPSHUP_CONFIG)
	}

	return result, nil
}

/**
* post: Un POST form-encoded a la API de Gupshup con apikey; devuelve {provider, response} con su respuesta ({status, messageId}). Un estado HTTP de error o
* un status distinto de submitted → MSG_GUPSHUP_STATUS con lo que dijo Gupshup
* @param path string, form url.Values
* @return et.Json, error
**/
func (s *Gupshup) post(path string, form url.Values) (et.Json, error) {
	req, err := http.NewRequest(http.MethodPost, s.BaseUrl+path, strings.NewReader(form.Encode()))
	if err != nil {
		return et.Json{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("apikey", s.ApiKey)

	res, err := s.client.Do(req)
	if err != nil {
		return et.Json{}, err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return et.Json{}, err
	}

	output := et.Json{}
	if err := json.Unmarshal(raw, &output); err != nil || res.StatusCode >= http.StatusBadRequest {
		return et.Json{}, fmt.Errorf(MSG_GUPSHUP_STATUS, res.StatusCode, strings.TrimSpace(string(raw)))
	}
	if status := output.Str("status"); status != "" && status != "submitted" {
		return et.Json{}, fmt.Errorf(MSG_GUPSHUP_STATUS, res.StatusCode, strings.TrimSpace(string(raw)))
	}

	return et.Json{"provider": "gupshup", "response": output}, nil
}

/**
* SendSMS: Gupshup (en este proveedor) no envía SMS
* @param message SMS
* @return et.Json, error
**/
func (s *Gupshup) SendSMS(message SMS) (et.Json, error) {
	return et.Json{}, fmt.Errorf(MSG_CHANNEL_NOT_SUPPORTED, "gupshup", "sms")
}

/**
* SendEmail: Gupshup no envía correos
* @param message Email
* @return et.Json, error
**/
func (s *Gupshup) SendEmail(message Email) (et.Json, error) {
	return et.Json{}, fmt.Errorf(MSG_CHANNEL_NOT_SUPPORTED, "gupshup", "email")
}

/**
* SendWhatsApp: text (mensaje de sesión) e image, document, audio y video (Media {mediaUrl, caption?, filename?}) van a POST /wa/api/v1/msg; template a
* POST /wa/api/v1/template/msg con template {id: TemplateId, params}: los placeholders del cuerpo en orden (templateData.body.placeholders) o, con Otp y sin
* ellos, el código. Sin TemplateId → MSG_GUPSHUP_TEMPLATE_ID; interactive → MSG_WHATSAPP_TYPE
* @param message WhatsApp
* @return et.Json, error
**/
func (s *Gupshup) SendWhatsApp(message WhatsApp) (et.Json, error) {
	form := url.Values{}
	form.Set("channel", "whatsapp")
	form.Set("source", cmp.Or(strings.TrimPrefix(message.From, "+"), s.Source))
	form.Set("destination", strings.TrimPrefix(message.To, "+"))
	form.Set("src.name", s.AppName)

	var content et.Json
	switch message.Type {
	case "text":
		content = et.Json{"type": "text", "text": message.Text}
	case "image", "document", "audio", "video":
		media := gupshupMedia[message.Type]
		content = et.Json{"type": media[0], media[1]: message.Media.Str("mediaUrl")}
		if caption := message.Media.Str("caption"); caption != "" && message.Type != "audio" {
			content["caption"] = caption
		}
		if message.Type == "image" {
			content["previewUrl"] = message.Media.Str("mediaUrl")
		}
		if filename := message.Media.Str("filename"); filename != "" && message.Type == "document" {
			content["filename"] = filename
		}
	case "template":
		if message.TemplateId == "" {
			return et.Json{}, errors.New(MSG_GUPSHUP_TEMPLATE_ID)
		}
		template, err := json.Marshal(et.Json{"id": message.TemplateId, "params": gupshupParamsOf(message.Template, message.Otp)})
		if err != nil {
			return et.Json{}, err
		}
		form.Set("template", string(template))
		return s.post("/wa/api/v1/template/msg", form)
	default:
		return et.Json{}, fmt.Errorf(MSG_WHATSAPP_TYPE, message.Type)
	}

	raw, err := json.Marshal(content)
	if err != nil {
		return et.Json{}, err
	}
	form.Set("message", string(raw))
	return s.post("/wa/api/v1/msg", form)
}

/**
* gupshupParamsOf: Los parámetros de una plantilla de Gupshup: los placeholders del cuerpo (templateData.body.placeholders, la forma de Infobip) en orden; con
* otp y sin placeholders, [otp] (una plantilla de autenticación)
* @param template et.Json, otp string
* @return []string
**/
func gupshupParamsOf(template et.Json, otp string) []string {
	result := template.Json("templateData").Json("body").ArrayStr("placeholders")
	if len(result) == 0 && otp != "" {
		return []string{otp}
	}
	if result == nil {
		return []string{}
	}

	return result
}
