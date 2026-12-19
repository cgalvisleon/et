package senders

import (
	"cmp"
	"encoding/json"
	"errors"
	"strings"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwsp"
)

// La entrada de Gupshup (core-studio F-79, 2026-12-19): Gupshup manda por POST a la URL de callback de la app (una por app,
// formato v2) un objeto {app, timestamp (ms), version: 2, type, payload}. type message es un mensaje que llegó (payload
// {id, source, type, payload, sender {phone, name, country_code}, context?}); message-event, el estado de uno enviado
// (payload {id, gsId, type: enqueued|failed|sent|delivered|read, destination, payload}: el id que dio el envío es gsId);
// billing-event, lo que cobra por la conversación (payload {deductions {type, model, source, billable}, references {id, gsId,
// conversationId, destination}}). ParseGupshupInbound los da con la forma de los de Meta (MetaEvent), como
// ParseInfobipInbound. Formas tomadas de la documentación pública de Gupshup; no se verificaron contra una cuenta real.
// Gupshup no firma sus avisos: lo que protege la URL es su parte secreta (el hook)

// GupshupBilling: el estado de un billing-event (lo que cobra Gupshup): un aviso de costo, no de entrega
const GupshupBilling = "billing"

// gupshupTypes: el tipo de mensaje de Gupshup → el de Meta
var gupshupTypes = map[string]string{
	"text":         "text",
	"image":        "image",
	"file":         "document",
	"audio":        "audio",
	"video":        "video",
	"sticker":      "sticker",
	"location":     "location",
	"contact":      "contacts",
	"button_reply": "interactive",
	"list_reply":   "interactive",
	"quick_reply":  "button",
}

// gupshupStatuses: el tipo de un message-event de Gupshup → el estado de Meta
var gupshupStatuses = map[string]string{
	"enqueued":  "sent",
	"sent":      "sent",
	"delivered": "delivered",
	"read":      "read",
	"failed":    "failed",
}

// gupshupBody: un aviso de Gupshup, tal como lo manda (solo lo que se lee)
type gupshupBody struct {
	App       string  `json:"app"`
	Timestamp int64   `json:"timestamp"`
	Type      string  `json:"type"`
	Payload   et.Json `json:"payload"`
}

/**
* ParseGupshupInbound: Los eventos de un aviso de Gupshup con la forma de MetaEvent: message → un mensaje (From es payload.source o payload.sender.phone),
* message-event → un estado (MessageId el gsId), billing-event → un estado GupshupBilling con Pricing {billable, category, pricing_model}; otro tipo
* (user-event…) no da eventos. Sin type o sin payload → MSG_GUPSHUP_INBOUND. DisplayPhone queda vacío: Gupshup no manda el número que recibe
* @param raw []byte
* @return []MetaEvent, error
**/
func ParseGupshupInbound(raw []byte) ([]MetaEvent, error) {
	var body gupshupBody
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if body.Type == "" || len(body.Payload) == 0 {
		return nil, errors.New(MSG_GUPSHUP_INBOUND)
	}

	seconds := body.Timestamp / 1000
	switch body.Type {
	case "message":
		return []MetaEvent{{Kind: MetaEventMessage, Message: gupshupMessageOf(body.Payload, seconds)}}, nil
	case "message-event":
		return []MetaEvent{{Kind: MetaEventStatus, Status: gupshupStatusOf(body.Payload, seconds)}}, nil
	case "billing-event":
		return []MetaEvent{{Kind: MetaEventStatus, Status: gupshupBillingOf(body.Payload, seconds)}}, nil
	}

	return []MetaEvent{}, nil
}

/**
* gupshupMessageOf: Un mensaje que llegó: el tipo de Gupshup como el de Meta, su contenido (payload.payload) en Content, el texto y la respuesta a botones o
* listas en Reply
* @param payload et.Json, seconds int64
* @return *jwsp.IncomingMessage
**/
func gupshupMessageOf(payload et.Json, seconds int64) *jwsp.IncomingMessage {
	sender := payload.Json("sender")
	content := payload.Json("payload")
	kind := strings.ToLower(payload.Str("type"))
	result := &jwsp.IncomingMessage{
		MessageId: payload.Str("id"),
		From:      cmp.Or(payload.TrimString("source"), sender.TrimString("phone")),
		Name:      sender.Str("name"),
		Type:      cmp.Or(gupshupTypes[kind], kind),
		Content:   content,
		Timestamp: seconds,
	}
	if context := payload.Json("context"); len(context) > 0 {
		result.Context = context
	}

	switch kind {
	case "text":
		result.Text = content.Str("text")
	case "image", "file", "video":
		result.Text = content.Str("caption")
	case "button_reply":
		result.Text = content.Str("title")
		result.Reply = &jwsp.Reply{Type: "button_reply", Id: cmp.Or(content.Str("id"), content.Str("postbackText")), Title: content.Str("title")}
	case "list_reply":
		result.Text = content.Str("title")
		result.Reply = &jwsp.Reply{Type: "list_reply", Id: cmp.Or(content.Str("id"), content.Str("postbackText")), Title: content.Str("title"), Description: content.Str("description")}
	case "quick_reply":
		result.Text = content.Str("text")
		result.Reply = &jwsp.Reply{Type: "button", Id: cmp.Or(content.Str("postbackText"), content.Str("text")), Title: content.Str("text")}
	}

	return result
}

/**
* gupshupStatusOf: Un estado de un mensaje enviado: el tipo (enqueued y sent → sent, delivered, read, failed) y, si falló, el error (payload.payload {code,
* reason}); MessageId el gsId (el id que dio el envío) o, sin él, el id
* @param payload et.Json, seconds int64
* @return *jwsp.Status
**/
func gupshupStatusOf(payload et.Json, seconds int64) *jwsp.Status {
	kind := strings.ToLower(payload.Str("type"))
	detail := payload.Json("payload")
	result := &jwsp.Status{
		MessageId: cmp.Or(payload.TrimString("gsId"), payload.TrimString("id")),
		Status:    cmp.Or(gupshupStatuses[kind], kind),
		Recipient: payload.Str("destination"),
		Timestamp: cmp.Or(detail.Int64("ts"), seconds),
	}
	if kind == "failed" {
		result.Errors = []jwsp.WebhookError{{Code: detail.Int("code"), Title: detail.Str("reason"), Message: detail.Str("reason")}}
	}

	return result
}

/**
* gupshupBillingOf: Lo que cobra Gupshup por un mensaje enviado (billing-event) como un estado GupshupBilling con Pricing {billable, category, pricing_model}
* (la forma del pricing de Meta, que usa el libro de costos de send); MessageId el gsId de references
* @param payload et.Json, seconds int64
* @return *jwsp.Status
**/
func gupshupBillingOf(payload et.Json, seconds int64) *jwsp.Status {
	deductions := payload.Json("deductions")
	references := payload.Json("references")
	return &jwsp.Status{
		MessageId: cmp.Or(references.TrimString("gsId"), references.TrimString("id")),
		Status:    GupshupBilling,
		Recipient: references.Str("destination"),
		Timestamp: seconds,
		Conversation: et.Json{
			"id": references.Str("conversationId"),
		},
		Pricing: et.Json{
			"billable":      deductions.ValBool(true, "billable"),
			"category":      strings.ToLower(deductions.Str("type")),
			"pricing_model": deductions.Str("model"),
		},
	}
}
