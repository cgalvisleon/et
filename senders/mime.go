package senders

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // los charsets que no son utf-8 (iso-8859-1, windows-1252…)
	"github.com/emersion/go-message/mail"
)

// EmailPartMax: lo más que se lee de una parte (cuerpo o adjunto); lo que pase se corta
const EmailPartMax = 25 << 20

/**
* ParseEmail: Un correo crudo (RFC 5322 con MIME) como InboundEmail: los encabezados (from, to, cc, reply-to, asunto, fecha, message-id, in-reply-to), el
* texto y el html del cuerpo (el primero de cada tipo; los charsets se pasan a utf-8) y los adjuntos. Un charset desconocido no es error: la parte queda
* como llegó
* @param raw []byte
* @return InboundEmail, error
**/
func ParseEmail(raw []byte) (InboundEmail, error) {
	result := InboundEmail{Size: len(raw), To: []string{}}
	reader, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return InboundEmail{}, err
	}
	defer reader.Close()

	header := reader.Header
	if list, err := header.AddressList("From"); err == nil && len(list) > 0 {
		result.From = list[0].Address
		result.FromName = list[0].Name
	}
	result.To = addressesOf(header, "To")
	result.Cc = addressesOf(header, "Cc")
	if list := addressesOf(header, "Reply-To"); len(list) > 0 {
		result.ReplyTo = list[0]
	}
	result.Subject, _ = header.Subject()
	result.Date, _ = header.Date()
	result.MessageId, _ = header.MessageID()
	if ids, err := header.MsgIDList("In-Reply-To"); err == nil && len(ids) > 0 {
		result.InReplyTo = ids[0]
	}

	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return result, err
		}
		if part == nil {
			break
		}

		body, err := io.ReadAll(io.LimitReader(part.Body, EmailPartMax))
		if err != nil {
			return result, err
		}

		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			kind, _, _ := h.ContentType()
			disposition, params, _ := h.ContentDisposition()
			filename := params["filename"]
			if filename == "" {
				_, ctParams, _ := h.ContentType()
				filename = ctParams["name"]
			}
			switch {
			case filename != "" || disposition == "attachment":
				result.Attachments = append(result.Attachments, Attachment{Filename: decodeWord(filename), ContentType: kind, Content: body})
			case kind == "text/html" && result.Html == "":
				result.Html = string(body)
			case (kind == "text/plain" || kind == "") && result.Text == "":
				result.Text = string(body)
			}
		case *mail.AttachmentHeader:
			kind, _, _ := h.ContentType()
			filename, _ := h.Filename()
			result.Attachments = append(result.Attachments, Attachment{Filename: filename, ContentType: kind, Content: body})
		}
	}

	return result, nil
}

/**
* addressesOf: Las direcciones de un encabezado de direcciones (sin el nombre); uno mal formado, ninguna
* @param header mail.Header, key string
* @return []string
**/
func addressesOf(header mail.Header, key string) []string {
	result := []string{}
	list, err := header.AddressList(key)
	if err != nil {
		return result
	}
	for _, item := range list {
		result = append(result, item.Address)
	}

	return result
}

/**
* decodeWord: Un nombre de archivo con palabras codificadas (=?utf-8?…?=) en texto; si no se puede, como llegó
* @param value string
* @return string
**/
func decodeWord(value string) string {
	if !strings.Contains(value, "=?") {
		return value
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}

	return decoded
}
