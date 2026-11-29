package senders

import (
	"net/http"
	"testing"
)

// infobipWhatsAppInbound: un aviso de WhatsApp que llegan (texto, imagen con contexto, botón, respuesta de lista y
// ubicación), con las formas de la documentación de Infobip
const infobipWhatsAppInbound = `{
  "results": [
    {"from": "573001112233", "to": "573009998877", "integrationType": "WHATSAPP", "receivedAt": "2026-11-27T15:04:05.000+0000",
     "messageId": "ABEG-1", "message": {"type": "TEXT", "text": "Hola"}, "contact": {"name": "Ana"}, "price": {"pricePerMessage": 0, "currency": "USD"}},
    {"from": "573001112233", "to": "573009998877", "integrationType": "WHATSAPP", "receivedAt": "2026-11-27T15:04:06.000+0000",
     "messageId": "ABEG-2", "message": {"type": "IMAGE", "url": "https://api.infobip.com/whatsapp/1/media/x", "caption": "factura", "context": {"from": "573009998877", "id": "OUT-1"}}, "contact": {"name": "Ana"}},
    {"from": "573001112233", "to": "573009998877", "integrationType": "WHATSAPP", "receivedAt": "2026-11-27T15:04:07.000+0000",
     "messageId": "ABEG-3", "message": {"type": "BUTTON", "text": "Sí", "payload": "SI"}},
    {"from": "573001112233", "to": "573009998877", "integrationType": "WHATSAPP", "receivedAt": "2026-11-27T15:04:08.000+0000",
     "messageId": "ABEG-4", "message": {"type": "INTERACTIVE_LIST_REPLY", "id": "row-2", "title": "Martes", "description": "Tarde"}},
    {"from": "573001112233", "to": "573009998877", "integrationType": "WHATSAPP", "receivedAt": "2026-11-27T15:04:09.000+0000",
     "messageId": "ABEG-5", "message": {"type": "LOCATION", "latitude": 4.6, "longitude": -74.08}}
  ],
  "messageCount": 5, "pendingMessageCount": 0
}`

// infobipSmsInbound: un SMS que llega (MO) con palabra clave
const infobipSmsInbound = `{"results": [{"messageId": "817790313235066447", "from": "573001112233", "to": "89100", "text": "CITA confirmo",
  "cleanText": "confirmo", "keyword": "CITA", "receivedAt": "2026-11-27T15:04:05.220+0000", "smsCount": 1, "callbackData": "cb"}],
  "messageCount": 1, "pendingMessageCount": 0}`

// infobipReports: un aviso de entrega con error, uno entregado (con su precio) y uno de lectura de WhatsApp
const infobipReports = `{"results": [
  {"bulkId": "B-1", "messageId": "OUT-1", "to": "573001112233", "sentAt": "2026-11-27T15:00:00.000+0000", "doneAt": "2026-11-27T15:00:05.000+0000",
   "status": {"groupId": 2, "groupName": "UNDELIVERABLE", "id": 9, "name": "UNDELIVERABLE_NOT_DELIVERED", "description": "Message sent not delivered"},
   "error": {"id": 1, "name": "EC_UNKNOWN_SUBSCRIBER", "description": "Unknown subscriber", "groupId": 1, "groupName": "HANDSET_ERRORS", "permanent": true},
   "callbackData": "{\"_origin\":{\"flow_id\":\"f-1\"}}"},
  {"messageId": "OUT-2", "to": "573001112233", "doneAt": "2026-11-27T15:00:06.000+0000",
   "status": {"groupName": "DELIVERED", "name": "DELIVERED_TO_HANDSET"}, "error": {"id": 0, "name": "NO_ERROR"},
   "price": {"pricePerMessage": 0.0045, "currency": "USD"}},
  {"messageId": "OUT-3", "to": "573001112233", "sentAt": "2026-11-27T15:00:00.000+0000", "seenAt": "2026-11-27T15:01:00.000+0000"}
]}`

/**
* TestParseInfobipWhatsApp: Los WhatsApp que llegan por Infobip salen como los de Meta
* @param t *testing.T
**/
func TestParseInfobipWhatsApp(t *testing.T) {
	events, err := ParseInfobipInbound([]byte(infobipWhatsAppInbound))
	if err != nil || len(events) != 5 {
		t.Fatalf("%v %d", err, len(events))
	}
	for _, event := range events {
		if event.Kind != MetaEventMessage || event.Message == nil || event.DisplayPhone != "573009998877" || event.Message.From != "573001112233" {
			t.Fatalf("evento %+v", event)
		}
	}

	text := events[0].Message
	if text.Type != "text" || text.Text != "Hola" || text.Name != "Ana" || text.MessageId != "ABEG-1" || text.Timestamp != 1795791845 {
		t.Errorf("texto %+v", text)
	}
	image := events[1].Message
	if image.Type != "image" || image.Text != "factura" || image.Context.Str("id") != "OUT-1" || image.Content.Str("url") == "" || image.Content["context"] != nil {
		t.Errorf("imagen %+v", image)
	}
	button := events[2].Message
	if button.Type != "button" || button.Reply == nil || button.Reply.Id != "SI" || button.Text != "Sí" {
		t.Errorf("botón %+v", button)
	}
	list := events[3].Message
	if list.Type != "interactive" || list.Reply == nil || list.Reply.Type != "list_reply" || list.Reply.Description != "Tarde" || list.Text != "Martes" {
		t.Errorf("lista %+v", list)
	}
	if location := events[4].Message; location.Type != "location" || location.Content.Num("latitude") != 4.6 {
		t.Errorf("ubicación %+v", location)
	}
}

/**
* TestParseInfobipSms: Un SMS que llega: tipo text con la palabra clave en content
* @param t *testing.T
**/
func TestParseInfobipSms(t *testing.T) {
	events, err := ParseInfobipInbound([]byte(infobipSmsInbound))
	if err != nil || len(events) != 1 {
		t.Fatalf("%v %d", err, len(events))
	}
	message := events[0].Message
	if events[0].Kind != MetaEventMessage || message.Type != "text" || message.Text != "CITA confirmo" || message.From != "573001112233" || events[0].DisplayPhone != "89100" {
		t.Errorf("sms %+v", events[0])
	}
	if message.Content.Str("keyword") != "CITA" || message.Content.Str("clean_text") != "confirmo" || message.Timestamp == 0 {
		t.Errorf("content %+v", message.Content)
	}
}

/**
* TestParseInfobipReports: Los avisos de entrega y de lectura salen como estados de Meta, con el error y el callback
* @param t *testing.T
**/
func TestParseInfobipReports(t *testing.T) {
	events, err := ParseInfobipInbound([]byte(infobipReports))
	if err != nil || len(events) != 3 {
		t.Fatalf("%v %d", err, len(events))
	}
	failed := events[0].Status
	if events[0].Kind != MetaEventStatus || failed.Status != "failed" || failed.MessageId != "OUT-1" || failed.Recipient != "573001112233" || failed.CallbackData == "" {
		t.Errorf("fallido %+v", failed)
	}
	if len(failed.Errors) != 1 || failed.Errors[0].Code != 1 || failed.Errors[0].Title != "EC_UNKNOWN_SUBSCRIBER" {
		t.Errorf("error %+v", failed.Errors)
	}
	if delivered := events[1].Status; delivered.Status != "delivered" || len(delivered.Errors) != 0 || delivered.Timestamp == 0 {
		t.Errorf("entregado %+v", delivered)
	}
	if pricing := events[1].Status.Pricing; pricing.Num("price") != 0.0045 || pricing.Str("currency") != "USD" || len(events[0].Status.Pricing) != 0 {
		t.Errorf("precio %+v", pricing)
	}
	if read := events[2].Status; read.Status != "read" || read.Timestamp == 0 {
		t.Errorf("leído %+v", read)
	}

	for _, raw := range []string{`{}`, `{"results": []}`, `no es json`} {
		if _, err := ParseInfobipInbound([]byte(raw)); err == nil {
			t.Errorf("%q pasa", raw)
		}
	}
}

/**
* TestMetaSubscribeOverride: Sin callback suscribe sin cuerpo (modo platform); con callback y verify token los manda como override; uno solo no llama
* @param t *testing.T
**/
func TestMetaSubscribeOverride(t *testing.T) {
	calls := []metaCall{}
	server := fakeMeta(t, &calls, func(call metaCall) (int, string) { return http.StatusOK, `{"success":true}` })
	defer server.Close()

	if _, err := metaOf(t, server.URL, "").SubscribeApp("", ""); err == nil {
		t.Error("sin waba_id pasa")
	}

	sender := metaOf(t, server.URL, "waba1")
	if result, err := sender.SubscribeApp("", ""); err != nil || !result.Bool("success") {
		t.Fatal(result, err)
	}
	if last := calls[len(calls)-1]; last.method != http.MethodPost || last.path != "/v25.0/waba1/subscribed_apps" || len(last.body) != 0 || last.auth != "Bearer tok" {
		t.Errorf("sin override %+v", last)
	}

	if _, err := sender.SubscribeApp("https://api.example.com/api/send/hooks/meta/abc", "vt-1"); err != nil {
		t.Fatal(err)
	}
	last := calls[len(calls)-1]
	if last.path != "/v25.0/waba1/subscribed_apps" || last.body.Str("override_callback_uri") != "https://api.example.com/api/send/hooks/meta/abc" || last.body.Str("verify_token") != "vt-1" {
		t.Errorf("override %+v", last)
	}

	count := len(calls)
	if _, err := sender.SubscribeApp("https://api.example.com/x", ""); err == nil || err.Error() != MSG_META_CALLBACK_REQUIRED || len(calls) != count {
		t.Errorf("sin verify token: %v", err)
	}
}
