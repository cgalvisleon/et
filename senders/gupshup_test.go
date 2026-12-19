package senders

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/cgalvisleon/et/et"
)

// gupshupCall: lo que recibió el Gupshup falso en un envío
type gupshupCall struct {
	Path        string
	ApiKey      string
	ContentType string
	Form        url.Values
}

/**
* fakeGupshup: Un Gupshup falso: guarda la ruta, la llave y el formulario de cada envío y responde status con answer
* @param t *testing.T, status int, answer string, call *gupshupCall
* @return *httptest.Server
**/
func fakeGupshup(t *testing.T, status int, answer string, call *gupshupCall) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("método %s", r.Method)
		}
		raw, _ := io.ReadAll(r.Body)
		form, err := url.ParseQuery(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		*call = gupshupCall{Path: r.URL.Path, ApiKey: r.Header.Get("apikey"), ContentType: r.Header.Get("Content-Type"), Form: form}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
}

/**
* gupshupOf: Un Gupshup contra url
* @param t *testing.T, url string
* @return Sender
**/
func gupshupOf(t *testing.T, url string) Sender {
	sender, err := New("gupshup", et.Json{"base_url": url, "api_key": "gk", "app_name": "MiApp", "source": "+573009998877"})
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

/**
* formJson: Un campo del formulario como et.Json
* @param t *testing.T, value string
* @return et.Json
**/
func formJson(t *testing.T, value string) et.Json {
	result := et.Json{}
	if err := json.Unmarshal([]byte(value), &result); err != nil {
		t.Fatalf("%s: %v", value, err)
	}
	return result
}

/**
* TestNewGupshup: NewGupshup exige api_key, app_name y source y pone la url por defecto
* @param t *testing.T
**/
func TestNewGupshup(t *testing.T) {
	if _, err := NewGupshup(et.Json{"api_key": "gk", "app_name": "MiApp"}); err == nil {
		t.Error("sin source debe fallar")
	}
	sender, err := NewGupshup(et.Json{"api_key": "gk", "app_name": "MiApp", "source": "573009998877"})
	if err != nil || sender.(*Gupshup).BaseUrl != gupshupUrl {
		t.Errorf("url por defecto: %v %v", sender, err)
	}
}

/**
* TestGupshupText: Un mensaje de sesión va form-encoded a /wa/api/v1/msg con apikey y devuelve el messageId
* @param t *testing.T
**/
func TestGupshupText(t *testing.T) {
	var call gupshupCall
	server := fakeGupshup(t, http.StatusAccepted, `{"status":"submitted","messageId":"gs-1"}`, &call)
	defer server.Close()

	result, err := gupshupOf(t, server.URL).SendWhatsApp(WhatsApp{To: "+573001112233", Type: "text", Text: "Hola"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Str("provider") != "gupshup" || result.Json("response").Str("messageId") != "gs-1" {
		t.Errorf("respuesta %v", result)
	}
	if call.Path != "/wa/api/v1/msg" || call.ApiKey != "gk" || call.ContentType != "application/x-www-form-urlencoded" {
		t.Errorf("llamada %+v", call)
	}
	form := call.Form
	if form.Get("channel") != "whatsapp" || form.Get("source") != "573009998877" || form.Get("destination") != "573001112233" || form.Get("src.name") != "MiApp" {
		t.Errorf("formulario %v", form)
	}
	if message := formJson(t, form.Get("message")); message.Str("type") != "text" || message.Str("text") != "Hola" {
		t.Errorf("message %v", message)
	}
}

/**
* TestGupshupMedia: Un documento va como file con su url y su nombre
* @param t *testing.T
**/
func TestGupshupMedia(t *testing.T) {
	var call gupshupCall
	server := fakeGupshup(t, http.StatusOK, `{"status":"submitted","messageId":"gs-2"}`, &call)
	defer server.Close()

	media := et.Json{"mediaUrl": "https://x.co/f.pdf", "caption": "factura", "filename": "f.pdf"}
	if _, err := gupshupOf(t, server.URL).SendWhatsApp(WhatsApp{To: "573001112233", Type: "document", Media: media}); err != nil {
		t.Fatal(err)
	}
	message := formJson(t, call.Form.Get("message"))
	if message.Str("type") != "file" || message.Str("url") != "https://x.co/f.pdf" || message.Str("filename") != "f.pdf" || message.Str("caption") != "factura" {
		t.Errorf("message %v", message)
	}
}

/**
* TestGupshupTemplate: Una plantilla va a /wa/api/v1/template/msg con su id y los placeholders en orden; sin id, MSG_GUPSHUP_TEMPLATE_ID; con otp y sin
* placeholders, el código como parámetro
* @param t *testing.T
**/
func TestGupshupTemplate(t *testing.T) {
	var call gupshupCall
	server := fakeGupshup(t, http.StatusAccepted, `{"status":"submitted","messageId":"gs-3"}`, &call)
	defer server.Close()
	sender := gupshupOf(t, server.URL)

	template := et.Json{"templateName": "bienvenida", "language": "es", "templateData": et.Json{"body": et.Json{"placeholders": []string{"Ana", "ACME"}}}}
	if _, err := sender.SendWhatsApp(WhatsApp{To: "573001112233", Type: "template", Template: template}); err == nil || err.Error() != MSG_GUPSHUP_TEMPLATE_ID {
		t.Errorf("sin id: %v", err)
	}

	result, err := sender.SendWhatsApp(WhatsApp{To: "573001112233", Type: "template", TemplateId: "tpl-uuid", Template: template})
	if err != nil {
		t.Fatal(err)
	}
	if call.Path != "/wa/api/v1/template/msg" || result.Json("response").Str("messageId") != "gs-3" {
		t.Errorf("llamada %+v %v", call, result)
	}
	sent := formJson(t, call.Form.Get("template"))
	params := sent.ArrayStr("params")
	if sent.Str("id") != "tpl-uuid" || len(params) != 2 || params[0] != "Ana" || params[1] != "ACME" {
		t.Errorf("template %v", sent)
	}

	if _, err := sender.SendWhatsApp(WhatsApp{To: "573001112233", Type: "template", TemplateId: "otp-uuid", Template: et.Json{"templateName": "codigo"}, Otp: "123456"}); err != nil {
		t.Fatal(err)
	}
	if params := formJson(t, call.Form.Get("template")).ArrayStr("params"); len(params) != 1 || params[0] != "123456" {
		t.Errorf("otp %v", params)
	}
}

/**
* TestGupshupErrors: Un error HTTP o un status distinto de submitted es un error con lo que dijo Gupshup; SMS, correo e interactive no se envían
* @param t *testing.T
**/
func TestGupshupErrors(t *testing.T) {
	var call gupshupCall
	server := fakeGupshup(t, http.StatusUnauthorized, `{"status":"error","message":"Authentication Failed"}`, &call)
	defer server.Close()
	sender := gupshupOf(t, server.URL)

	if _, err := sender.SendWhatsApp(WhatsApp{To: "573001112233", Type: "text", Text: "x"}); err == nil {
		t.Error("401 debe fallar")
	}
	if _, err := sender.SendWhatsApp(WhatsApp{To: "573001112233", Type: "interactive"}); err == nil {
		t.Error("interactive no se envía")
	}
	if _, err := sender.SendSMS(SMS{To: "573001112233", Text: "x"}); err == nil {
		t.Error("SMS no se envía")
	}
	if _, err := sender.SendEmail(Email{To: "a@b.co"}); err == nil {
		t.Error("correo no se envía")
	}
}

// gupshupInbound: un texto que llega con el número en payload.source
const gupshupInbound = `{"app":"MiApp","timestamp":1795791845000,"version":2,"type":"message","payload":{"id":"ABEG-1","source":"573001112233","type":"text",
  "payload":{"text":"Hola"},"sender":{"phone":"573001112233","name":"Ana","country_code":"57","dial_code":"3001112233"}}}`

// gupshupInboundSender: una respuesta de lista con el número solo en payload.sender.phone y contexto
const gupshupInboundSender = `{"app":"MiApp","timestamp":1795791846000,"version":2,"type":"message","payload":{"id":"ABEG-2","type":"list_reply",
  "payload":{"title":"Martes","id":"row-2","reply":"Martes 2","postbackText":"row-2","description":"Tarde"},"sender":{"phone":"573001112233","name":"Ana"},
  "context":{"id":"wamid-1","gsId":"gs-1"}}}`

// gupshupEvents: un enviado, uno fallido y uno de lectura
const (
	gupshupSent    = `{"app":"MiApp","timestamp":1795791847000,"version":2,"type":"message-event","payload":{"id":"wamid-1","gsId":"gs-1","type":"sent","destination":"573001112233","payload":{"ts":1795791847}}}`
	gupshupFailed  = `{"app":"MiApp","timestamp":1795791848000,"version":2,"type":"message-event","payload":{"id":"gs-2","gsId":"gs-2","type":"failed","destination":"573001112233","payload":{"code":1002,"reason":"Number Does Not Exists On WhatsApp"}}}`
	gupshupBilling = `{"app":"MiApp","timestamp":1795791849000,"version":2,"type":"billing-event","payload":{"deductions":{"type":"UTILITY","model":"PMP","source":"whatsapp","billable":true},
  "references":{"id":"wamid-1","gsId":"gs-1","conversationId":"c-1","destination":"573001112233"}}}`
)

/**
* TestParseGupshupMessage: Los mensajes que llegan por Gupshup salen como los de Meta, con el número en source o en sender.phone
* @param t *testing.T
**/
func TestParseGupshupMessage(t *testing.T) {
	events, err := ParseGupshupInbound([]byte(gupshupInbound))
	if err != nil || len(events) != 1 || events[0].Kind != MetaEventMessage {
		t.Fatalf("%v %+v", err, events)
	}
	text := events[0].Message
	if text.MessageId != "ABEG-1" || text.From != "573001112233" || text.Name != "Ana" || text.Type != "text" || text.Text != "Hola" || text.Timestamp != 1795791845 {
		t.Errorf("texto %+v", text)
	}

	events, err = ParseGupshupInbound([]byte(gupshupInboundSender))
	if err != nil || len(events) != 1 {
		t.Fatalf("%v %+v", err, events)
	}
	reply := events[0].Message
	if reply.From != "573001112233" || reply.Type != "interactive" || reply.Text != "Martes" || reply.Context.Str("gsId") != "gs-1" {
		t.Errorf("lista %+v", reply)
	}
	if reply.Reply == nil || reply.Reply.Type != "list_reply" || reply.Reply.Id != "row-2" || reply.Reply.Description != "Tarde" {
		t.Errorf("respuesta %+v", reply.Reply)
	}
}

/**
* TestParseGupshupEvents: Los message-event son estados con el gsId como id; el fallido trae su error; billing-event es un estado billing con su pricing
* @param t *testing.T
**/
func TestParseGupshupEvents(t *testing.T) {
	events, err := ParseGupshupInbound([]byte(gupshupSent))
	if err != nil || len(events) != 1 || events[0].Kind != MetaEventStatus {
		t.Fatalf("%v %+v", err, events)
	}
	sent := events[0].Status
	if sent.MessageId != "gs-1" || sent.Status != "sent" || sent.Recipient != "573001112233" || sent.Timestamp != 1795791847 {
		t.Errorf("enviado %+v", sent)
	}

	events, _ = ParseGupshupInbound([]byte(gupshupFailed))
	failed := events[0].Status
	if failed.Status != "failed" || len(failed.Errors) != 1 || failed.Errors[0].Code != 1002 {
		t.Errorf("fallido %+v", failed)
	}

	events, _ = ParseGupshupInbound([]byte(gupshupBilling))
	billing := events[0].Status
	if billing.Status != GupshupBilling || billing.MessageId != "gs-1" || billing.Pricing.Str("category") != "utility" || !billing.Pricing.Bool("billable") {
		t.Errorf("cobro %+v", billing)
	}
}

/**
* TestParseGupshupInvalid: Sin type es un error; JSON inválido también; un user-event no da eventos
* @param t *testing.T
**/
func TestParseGupshupInvalid(t *testing.T) {
	if _, err := ParseGupshupInbound([]byte(`{"app":"MiApp"}`)); err == nil || err.Error() != MSG_GUPSHUP_INBOUND {
		t.Errorf("sin type: %v", err)
	}
	if _, err := ParseGupshupInbound([]byte(`{`)); err == nil {
		t.Error("JSON inválido debe fallar")
	}
	events, err := ParseGupshupInbound([]byte(`{"app":"MiApp","type":"user-event","payload":{"phone":"573001112233","type":"opted-in"}}`))
	if err != nil || len(events) != 0 {
		t.Errorf("user-event: %v %+v", err, events)
	}
}
