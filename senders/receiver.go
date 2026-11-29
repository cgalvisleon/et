package senders

import (
	"context"
	"fmt"
	"time"

	"github.com/cgalvisleon/et/et"
)

// La entrada de correo (F-48, tarea 5 de core-studio): un Receiver lee los correos que llegan a un buzón. No guarda
// nada: quien llama da el cursor (EmailCursor) y guarda el que le devuelven; así el mismo buzón lo puede leer cualquier
// proceso que tenga el cursor. Un Receiver es una conexión: no es seguro usarlo desde varias goroutines a la vez

// InboundEmail: un correo que llegó al buzón, ya parseado (MIME): Text y Html son las partes del cuerpo y Attachments
// los adjuntos (también los inline con nombre de archivo). Uid es el UID IMAP en el buzón (con UidValidity del cursor)
type InboundEmail struct {
	Uid         uint32       `json:"uid"`
	MessageId   string       `json:"message_id"`
	InReplyTo   string       `json:"in_reply_to,omitempty"`
	From        string       `json:"from"`
	FromName    string       `json:"from_name,omitempty"`
	To          []string     `json:"to"`
	Cc          []string     `json:"cc,omitempty"`
	ReplyTo     string       `json:"reply_to,omitempty"`
	Subject     string       `json:"subject"`
	Date        time.Time    `json:"date"`
	Text        string       `json:"text"`
	Html        string       `json:"html"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Size        int          `json:"size"`
}

// EmailCursor: hasta dónde se leyó un buzón: el UIDVALIDITY del buzón y el último UID entregado. Un cursor vacío (o de
// otro UIDVALIDITY: el buzón se recreó) no entrega lo que ya estaba: arranca en el último UID que hay y desde ahí lee lo
// nuevo, así un buzón con años de correo no se reparte entero la primera vez
type EmailCursor struct {
	UidValidity uint32 `json:"uid_validity"`
	LastUid     uint32 `json:"last_uid"`
}

// MailboxState: lo que responde Check: el buzón, cuántos correos tiene, el próximo UID, su UIDVALIDITY y si el servidor
// avisa de los nuevos (IDLE) o hay que sondear
type MailboxState struct {
	Mailbox     string `json:"mailbox"`
	Messages    uint32 `json:"messages"`
	UidNext     uint32 `json:"uid_next"`
	UidValidity uint32 `json:"uid_validity"`
	Idle        bool   `json:"idle"`
}

/**
* ToJson
* @return et.Json
**/
func (s MailboxState) ToJson() et.Json {
	return et.Json{"mailbox": s.Mailbox, "messages": s.Messages, "uid_next": s.UidNext, "uid_validity": s.UidValidity, "idle": s.Idle}
}

// Receiver: un buzón del que se leen los correos que llegan
//   - Check: se conecta, entra y abre el buzón (lo que hace «Probar»)
//   - ReadEmails: los correos con UID mayor que el del cursor (a lo sumo Max por llamada, sin marcarlos leídos) y el
//     cursor nuevo; con un cursor vacío o de otro UIDVALIDITY, ninguno y el cursor al final del buzón
//   - MarkRead: marca leídos (\Seen) esos UIDs
//   - Wait: espera correo nuevo: con IDLE hasta que el servidor avise o pase interval; sin IDLE, interval (sondeo).
//     Vuelve antes si se cancela ctx
//   - Close: cierra la sesión
type Receiver interface {
	Check(ctx context.Context) (MailboxState, error)
	ReadEmails(ctx context.Context, cursor EmailCursor) ([]InboundEmail, EmailCursor, error)
	MarkRead(ctx context.Context, uids ...uint32) error
	Wait(ctx context.Context, interval time.Duration) error
	Close() error
}

// receivers: los proveedores de entrada de correo por su id
var receivers = map[string]func(params et.Json) (Receiver, error){
	"imap": NewImap,
}

/**
* NewReceiver: Un buzón de entrada con sus parámetros (imap: host, port, security, username, password, mailbox)
* @param provider string, params et.Json
* @return Receiver, error
**/
func NewReceiver(provider string, params et.Json) (Receiver, error) {
	create, ok := receivers[provider]
	if !ok {
		return nil, fmt.Errorf(MSG_RECEIVER_NOT_FOUND, provider)
	}

	return create(params)
}
