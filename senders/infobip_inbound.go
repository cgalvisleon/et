package senders

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/jwsp"
)

// La entrada de Infobip (F-48, tarea 6 de core-studio): Infobip manda por POST a la URL que se le da (en su portal o en
// la configuración del número) {results: [...], messageCount, pendingMessageCount}. Cada resultado es un mensaje que
// llegó (WhatsApp: message {type, …} e integrationType WHATSAPP; SMS: text, cleanText y keyword) o un aviso de entrega
// (status {groupName, name, description} y error) o de lectura (seenAt). ParseInfobipInbound los da con la forma de los de
// Meta (MetaEvent), así quien recibe trata igual a los dos proveedores. Formas tomadas de la documentación de Infobip
// («Receive WhatsApp messages», «Receive SMS», «Delivery reports»); no se verificaron contra una cuenta real. Infobip no
// firma sus avisos: lo que protege la URL es su parte secreta (el hook), que pone quien la publica

// infobipTimeLayout: el formato de las fechas de Infobip (2019-08-28T11:05:54.522+0000)
const infobipTimeLayout = "2006-01-02T15:04:05.000-0700"

// infobipTypes: el tipo de mensaje de Infobip → el de Meta
var infobipTypes = map[string]string{
	"TEXT":                     "text",
	"IMAGE":                    "image",
	"DOCUMENT":                 "document",
	"STICKER":                  "sticker",
	"LOCATION":                 "location",
	"CONTACT":                  "contacts",
	"VIDEO":                    "video",
	"VOICE":                    "audio",
	"AUDIO":                    "audio",
	"BUTTON":                   "button",
	"INTERACTIVE_BUTTON_REPLY": "interactive",
	"INTERACTIVE_LIST_REPLY":   "interactive",
	"ORDER":                    "order",
}

// infobipStatuses: el grupo del estado de Infobip → el estado de Meta
var infobipStatuses = map[string]string{
	"PENDING":       "sent",
	"DELIVERED":     "delivered",
	"UNDELIVERABLE": "failed",
	"EXPIRED":       "failed",
	"REJECTED":      "failed",
}

// infobipResult: un resultado del aviso, tal como lo manda Infobip (solo lo que se lee)
type infobipResult struct {
	MessageId       string  `json:"messageId"`
	From            string  `json:"from"`
	To              string  `json:"to"`
	IntegrationType string  `json:"integrationType"`
	ReceivedAt      string  `json:"receivedAt"`
	Text            string  `json:"text"`
	CleanText       string  `json:"cleanText"`
	Keyword         string  `json:"keyword"`
	CallbackData    string  `json:"callbackData"`
	Message         et.Json `json:"message"`
	Contact         struct {
		Name string `json:"name"`
	} `json:"contact"`
	Status *struct {
		GroupName   string `json:"groupName"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"status"`
	Error *struct {
		Id          int    `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
		GroupName   string `json:"groupName"`
	} `json:"error"`
	Price *struct {
		PricePerMessage float64 `json:"pricePerMessage"`
		Currency        string  `json:"currency"`
	} `json:"price"`
	SentAt string `json:"sentAt"`
	DoneAt string `json:"doneAt"`
	SeenAt string `json:"seenAt"`
}

/**
* ParseInfobipInbound: Los eventos de un aviso de Infobip (WhatsApp o SMS que llegan, avisos de entrega y de lectura) con la forma de MetaEvent: DisplayPhone es
* el número que recibe (to) y PhoneNumberId queda vacío. Sin results → MSG_INFOBIP_INBOUND
* @param raw []byte
* @return []MetaEvent, error
**/
func ParseInfobipInbound(raw []byte) ([]MetaEvent, error) {
	var body struct {
		Results []infobipResult `json:"results"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if len(body.Results) == 0 {
		return nil, errors.New(MSG_INFOBIP_INBOUND)
	}

	result := []MetaEvent{}
	for _, item := range body.Results {
		switch {
		case item.Status != nil || item.SeenAt != "":
			result = append(result, MetaEvent{Kind: MetaEventStatus, DisplayPhone: item.From, Status: infobipStatusOf(item)})
		default:
			result = append(result, MetaEvent{Kind: MetaEventMessage, DisplayPhone: item.To, Message: infobipMessageOf(item)})
		}
	}

	return result, nil
}

/**
* infobipUnix: Una fecha de Infobip en segundos Unix; vacía o mal formada, 0
* @param value string
* @return int64
**/
func infobipUnix(value string) int64 {
	if value == "" {
		return 0
	}
	at, err := time.Parse(infobipTimeLayout, value)
	if err != nil {
		if at, err = time.Parse(time.RFC3339Nano, value); err != nil {
			return 0
		}
	}

	return at.Unix()
}

/**
* infobipMessageOf: Un mensaje que llegó: WhatsApp con message {type, …}; SMS con text (Type text, Content {text, clean_text, keyword})
* @param item infobipResult
* @return *jwsp.IncomingMessage
**/
func infobipMessageOf(item infobipResult) *jwsp.IncomingMessage {
	result := &jwsp.IncomingMessage{
		MessageId: item.MessageId,
		From:      item.From,
		Name:      item.Contact.Name,
		Timestamp: infobipUnix(item.ReceivedAt),
	}

	if item.Message == nil {
		result.Type = "text"
		result.Text = item.Text
		result.Content = et.Json{"text": item.Text, "clean_text": item.CleanText, "keyword": item.Keyword}
		return result
	}

	kind := strings.ToUpper(item.Message.Str("type"))
	result.Type = infobipTypes[kind]
	if result.Type == "" {
		result.Type = strings.ToLower(kind)
	}
	content := et.Json{}
	for key, value := range item.Message {
		if key != "type" && key != "context" {
			content[key] = value
		}
	}
	result.Content = content
	if context := item.Message.Json("context"); len(context) > 0 {
		result.Context = context
	}

	switch kind {
	case "TEXT":
		result.Text = item.Message.Str("text")
	case "IMAGE", "DOCUMENT", "VIDEO":
		result.Text = item.Message.Str("caption")
	case "BUTTON":
		result.Text = item.Message.Str("text")
		result.Reply = &jwsp.Reply{Type: "button", Id: item.Message.Str("payload"), Title: item.Message.Str("text")}
	case "INTERACTIVE_BUTTON_REPLY":
		result.Text = item.Message.Str("title")
		result.Reply = &jwsp.Reply{Type: "button_reply", Id: item.Message.Str("id"), Title: item.Message.Str("title")}
	case "INTERACTIVE_LIST_REPLY":
		result.Text = item.Message.Str("title")
		result.Reply = &jwsp.Reply{Type: "list_reply", Id: item.Message.Str("id"), Title: item.Message.Str("title"), Description: item.Message.Str("description")}
	}

	return result
}

/**
* infobipStatusOf: Un aviso de entrega (status.groupName → sent, delivered o failed) o de lectura (seenAt → read), con el error si no es NO_ERROR y
* el precio del mensaje (price) en Pricing
* @param item infobipResult
* @return *jwsp.Status
**/
func infobipStatusOf(item infobipResult) *jwsp.Status {
	result := &jwsp.Status{
		MessageId:    item.MessageId,
		Recipient:    item.To,
		CallbackData: item.CallbackData,
		Timestamp:    infobipUnix(item.DoneAt),
	}

	if item.SeenAt != "" {
		result.Status = "read"
		result.Timestamp = infobipUnix(item.SeenAt)
		return result
	}

	result.Status = infobipStatuses[strings.ToUpper(item.Status.GroupName)]
	if result.Status == "" {
		result.Status = strings.ToLower(item.Status.GroupName)
	}
	if item.Error != nil && item.Error.Id != 0 {
		result.Errors = []jwsp.WebhookError{{Code: item.Error.Id, Title: item.Error.Name, Message: item.Error.Description, Details: item.Status.Description}}
	}
	// Lo que cobró Infobip por el mensaje, en Pricing como {price, currency} (el de Meta trae {billable, pricing_model, category})
	if item.Price != nil {
		result.Pricing = et.Json{"price": item.Price.PricePerMessage, "currency": item.Price.Currency}
	}

	return result
}
