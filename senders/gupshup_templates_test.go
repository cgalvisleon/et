package senders

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cgalvisleon/et/et"
)

// gupshupTemplateCall: lo que recibió el Gupshup falso en una llamada de plantillas
type gupshupTemplateCall struct {
	Method string
	Path   string
	ApiKey string
	Form   url.Values
}

/**
* fakeGupshupTemplates: Un Gupshup falso para las plantillas: guarda método, ruta, llave y formulario y responde status con answer
* @param t *testing.T, status int, answer string, call *gupshupTemplateCall
* @return *httptest.Server
**/
func fakeGupshupTemplates(t *testing.T, status int, answer string, call *gupshupTemplateCall) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, err := url.ParseQuery(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		*call = gupshupTemplateCall{Method: r.Method, Path: r.URL.Path, ApiKey: r.Header.Get("apikey"), Form: form}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, answer)
	}))
}

/**
* gupshupManagerOf: Un Gupshup contra url como TemplateManager, con app_id
* @param t *testing.T, url, appId string
* @return TemplateManager
**/
func gupshupManagerOf(t *testing.T, url, appId string) TemplateManager {
	sender, err := New("gupshup", et.Json{"base_url": url, "api_key": "gk", "app_name": "MiApp", "source": "573009998877", "app_id": appId})
	if err != nil {
		t.Fatal(err)
	}
	manager, ok := sender.(TemplateManager)
	if !ok {
		t.Fatal("gupshup no es un TemplateManager")
	}
	return manager
}

func TestGupshupPublishTemplate(t *testing.T) {
	call := gupshupTemplateCall{}
	answer := `{"status":"success","template":{"id":"tpl-123","elementName":"bienvenida_cliente","languageCode":"es","category":"UTILITY","status":"pending"}}`
	server := fakeGupshupTemplates(t, http.StatusOK, answer, &call)
	defer server.Close()

	manager := gupshupManagerOf(t, server.URL, "app-9")
	template := WhatsAppTemplate{Name: "Bienvenida Cliente", Language: "es", Category: "UTILITY", Structure: et.Json{
		"header": et.Json{"format": "TEXT", "text": "Hola {{1}}", "example": "Ana"},
		"body":   et.Json{"text": "Tu pedido {{1}} llega el {{2}}", "examples": []string{"P-1", "lunes"}},
		"footer": et.Json{"text": "Gracias"},
		"buttons": []et.Json{
			{"type": "QUICK_REPLY", "text": "Ok"},
			{"type": "URL", "text": "Ver", "url": "https://x.co/p/{{1}}", "urlExample": "https://x.co/p/P-1"},
		},
	}}
	state, err := manager.PublishWhatsAppTemplate("", template)
	if err != nil {
		t.Fatal(err)
	}

	if call.Method != http.MethodPost || call.Path != "/wa/app/app-9/template" || call.ApiKey != "gk" {
		t.Fatalf("llamada %+v", call)
	}
	want := map[string]string{
		"elementName":                 "bienvenida_cliente",
		"languageCode":                "es",
		"category":                    "UTILITY",
		"templateType":                "TEXT",
		"vertical":                    "bienvenida_cliente",
		"content":                     "Tu pedido {{1}} llega el {{2}}",
		"example":                     "Tu pedido P-1 llega el lunes",
		"header":                      "Hola {{1}}",
		"exampleHeader":               "Hola Ana",
		"footer":                      "Gracias",
		"enableSample":                "false",
		"allowTemplateCategoryChange": "false",
	}
	for key, value := range want {
		if got := call.Form.Get(key); got != value {
			t.Errorf("%s = %q, se esperaba %q", key, got, value)
		}
	}

	buttons := []et.Json{}
	if err := json.Unmarshal([]byte(call.Form.Get("buttons")), &buttons); err != nil {
		t.Fatal(err)
	}
	if len(buttons) != 2 || buttons[0].Str("type") != "QUICK_REPLY" || buttons[1].Str("url") != "https://x.co/p/{{1}}" || buttons[1].ArrayStr("example")[0] != "https://x.co/p/P-1" {
		t.Fatalf("botones %v", buttons)
	}

	if state.Id != "tpl-123" || state.Status != "PENDING" || state.Name != "bienvenida_cliente" || state.Category != "UTILITY" {
		t.Fatalf("estado %+v", state)
	}
}

func TestGupshupPublishAuthTemplate(t *testing.T) {
	call := gupshupTemplateCall{}
	server := fakeGupshupTemplates(t, http.StatusOK, `{"status":"success","template":{"id":"tpl-otp"}}`, &call)
	defer server.Close()

	manager := gupshupManagerOf(t, server.URL, "app-9")
	template := WhatsAppTemplate{Name: "codigo", Language: "es", Category: "AUTHENTICATION", Structure: et.Json{
		"body":    et.Json{"addSecurityRecommendation": true},
		"footer":  et.Json{"codeExpirationMinutes": 10},
		"buttons": []et.Json{{"otpType": "COPY_CODE", "text": "Copiar"}},
	}}
	state, err := manager.PublishWhatsAppTemplate("", template)
	if err != nil {
		t.Fatal(err)
	}

	if call.Form.Get("category") != "AUTHENTICATION" || call.Form.Get("addSecurityRecommendation") != "true" || call.Form.Get("codeExpirationMinutes") != "10" {
		t.Fatalf("formulario %v", call.Form)
	}
	if !strings.HasPrefix(call.Form.Get("example"), "123456") || !strings.Contains(call.Form.Get("buttons"), `"otp_type":"COPY_CODE"`) {
		t.Fatalf("formulario %v", call.Form)
	}
	if state.Id != "tpl-otp" || state.Status != "PENDING" || state.Category != "AUTHENTICATION" {
		t.Fatalf("estado %+v", state)
	}
}

func TestGupshupPublishErrors(t *testing.T) {
	call := gupshupTemplateCall{}
	server := fakeGupshupTemplates(t, http.StatusOK, `{"status":"error","message":"Template Already exists"}`, &call)
	defer server.Close()

	template := WhatsAppTemplate{Name: "x", Language: "es", Category: "UTILITY", Structure: et.Json{"body": et.Json{"text": "Hola"}}}
	if _, err := gupshupManagerOf(t, server.URL, "app-9").PublishWhatsAppTemplate("", template); err == nil || !strings.Contains(err.Error(), "Template Already exists") {
		t.Fatalf("error %v", err)
	}

	if _, err := gupshupManagerOf(t, server.URL, "").PublishWhatsAppTemplate("", template); err == nil || err.Error() != MSG_GUPSHUP_APP_ID {
		t.Fatalf("sin app_id: %v", err)
	}

	edit := template
	edit.Id = "tpl-1"
	if _, err := gupshupManagerOf(t, server.URL, "app-9").PublishWhatsAppTemplate("", edit); err == nil || !strings.Contains(err.Error(), "tpl-1") {
		t.Fatalf("con id: %v", err)
	}

	bad := fakeGupshupTemplates(t, http.StatusUnauthorized, `{"status":"error","message":"Authentication Failed"}`, &call)
	defer bad.Close()
	if _, err := gupshupManagerOf(t, bad.URL, "app-9").PublishWhatsAppTemplate("", template); err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Authentication Failed") {
		t.Fatalf("401: %v", err)
	}
}

func TestGupshupTemplateState(t *testing.T) {
	call := gupshupTemplateCall{}
	answer := `{"status":"success","templates":[
		{"id":"a","elementName":"otra","languageCode":"es","status":"APPROVED"},
		{"id":"b","elementName":"bienvenida","languageCode":"en_US","status":"APPROVED"},
		{"id":"c","elementName":"bienvenida","languageCode":"es","category":"MARKETING","status":"rejected","reason":"INVALID_FORMAT"}
	]}`
	server := fakeGupshupTemplates(t, http.StatusOK, answer, &call)
	defer server.Close()

	manager := gupshupManagerOf(t, server.URL, "app-9")
	state, found, err := manager.WhatsAppTemplateState("", "bienvenida", "es")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if call.Method != http.MethodGet || call.Path != "/wa/app/app-9/template" {
		t.Fatalf("llamada %+v", call)
	}
	if state.Id != "c" || state.Status != "REJECTED" || state.Reason != "INVALID_FORMAT" || state.Category != "MARKETING" || state.Quality != "UNKNOWN" {
		t.Fatalf("estado %+v", state)
	}
	if state.ToJson().Str("reason") != "INVALID_FORMAT" {
		t.Fatalf("json %v", state.ToJson())
	}

	if _, found, err := manager.WhatsAppTemplateState("", "no_esta", "es"); err != nil || found {
		t.Fatal(found, err)
	}
}

func TestGupshupDeleteTemplate(t *testing.T) {
	call := gupshupTemplateCall{}
	server := fakeGupshupTemplates(t, http.StatusOK, `{"status":"success"}`, &call)
	defer server.Close()

	if err := gupshupManagerOf(t, server.URL, "app-9").DeleteWhatsAppTemplate("", "bienvenida"); err != nil {
		t.Fatal(err)
	}
	if call.Method != http.MethodDelete || call.Path != "/wa/app/app-9/template/bienvenida" {
		t.Fatalf("llamada %+v", call)
	}

	empty := fakeGupshupTemplates(t, http.StatusNoContent, ``, &call)
	defer empty.Close()
	if err := gupshupManagerOf(t, empty.URL, "app-9").DeleteWhatsAppTemplate("", "bienvenida"); err != nil {
		t.Fatal(err)
	}

	if err := gupshupManagerOf(t, server.URL, "").DeleteWhatsAppTemplate("", "x"); err == nil || err.Error() != MSG_GUPSHUP_APP_ID {
		t.Fatalf("sin app_id: %v", err)
	}
}

func TestGupshupElementOf(t *testing.T) {
	if got := gupshupElementOf(" Hola Mundo-2 "); got != "hola_mundo_2" {
		t.Fatal(got)
	}
	if got := gupshupElementOf(strings.Repeat("a", 200)); len(got) != gupshupElementMax {
		t.Fatal(len(got))
	}
}
