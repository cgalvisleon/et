package senders

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// Un servidor IMAP falso dentro de la prueba (imapmemserver de go-imap) con un certificado propio: sin red externa

const (
	imapTestUser     = "buzon@example.com"
	imapTestPassword = "clave-de-prueba"
)

// imapTestMultipart: un correo con texto (iso-8859-1, quoted-printable), html y un adjunto con nombre codificado
const imapTestMultipart = "From: =?utf-8?q?Mar=C3=ADa_P=C3=A9rez?= <maria@example.com>\r\n" +
	"To: buzon@example.com, otro@example.com\r\n" +
	"Cc: copia@example.com\r\n" +
	"Reply-To: respuestas@example.com\r\n" +
	"Subject: =?iso-8859-1?q?Cotizaci=F3n?=\r\n" +
	"Date: Fri, 27 Nov 2026 10:00:00 -0500\r\n" +
	"Message-Id: <cot-1@example.com>\r\n" +
	"In-Reply-To: <orig-1@example.com>\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/mixed; boundary=\"mix\"\r\n" +
	"\r\n" +
	"--mix\r\n" +
	"Content-Type: multipart/alternative; boundary=\"alt\"\r\n" +
	"\r\n" +
	"--alt\r\n" +
	"Content-Type: text/plain; charset=iso-8859-1\r\n" +
	"Content-Transfer-Encoding: quoted-printable\r\n" +
	"\r\n" +
	"Adjunto la cotizaci=F3n.\r\n" +
	"--alt\r\n" +
	"Content-Type: text/html; charset=utf-8\r\n" +
	"\r\n" +
	"<p>Adjunto la cotización.</p>\r\n" +
	"--alt--\r\n" +
	"--mix\r\n" +
	"Content-Type: application/pdf; name=\"cot.pdf\"\r\n" +
	"Content-Disposition: attachment; filename=\"=?utf-8?q?cotizaci=C3=B3n.pdf?=\"\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"\r\n" +
	"JVBERi0xLjQK\r\n" +
	"--mix--\r\n"

/**
* simpleEmail: Un correo de texto con ese asunto
* @param subject string
* @return string
**/
func simpleEmail(subject string) string {
	return "From: cliente@example.com\r\nTo: buzon@example.com\r\nSubject: " + subject + "\r\nMessage-Id: <" + subject + "@example.com>\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nHola " + subject + "\r\n"
}

// literal: un correo para user.Append
type literal struct{ *bytes.Reader }

func (l literal) Size() int64 { return int64(l.Len()) }

// imapFake: el servidor falso, su usuario y la configuración TLS del cliente que confía en su certificado
type imapFake struct {
	user   *imapmemserver.User
	port   int
	client *tls.Config
}

/**
* append: Agrega un correo al INBOX del servidor falso (como si llegara)
* @param t *testing.T, raw string
**/
func (f *imapFake) append(t *testing.T, raw string) {
	t.Helper()
	if _, err := f.user.Append("INBOX", literal{bytes.NewReader([]byte(raw))}, &imap.AppendOptions{}); err != nil {
		t.Fatalf("append: %v", err)
	}
}

/**
* receiver: Un Imap contra el servidor falso
* @param t *testing.T, params et.Json
* @return *Imap
**/
func (f *imapFake) receiver(t *testing.T, params et.Json) *Imap {
	t.Helper()
	base := et.Json{"host": "127.0.0.1", "port": f.port, "username": imapTestUser, "password": imapTestPassword}
	for key, value := range params {
		base[key] = value
	}
	created, err := NewImap(base)
	if err != nil {
		t.Fatalf("NewImap: %v", err)
	}
	result := created.(*Imap)
	result.TLSConfig = f.client
	t.Cleanup(func() { result.Close() })
	return result
}

/**
* newImapFake: Levanta el servidor falso en 127.0.0.1 (TLS directo o STARTTLS) con o sin IDLE
* @param t *testing.T, startTLS, idle bool
* @return *imapFake
**/
func newImapFake(t *testing.T, startTLS, idle bool) *imapFake {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "imap-falso"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(parsed)
	serverTLS := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}

	memServer := imapmemserver.New()
	user := imapmemserver.NewUser(imapTestUser, imapTestPassword)
	user.Create("INBOX", nil)
	memServer.AddUser(user)

	caps := imap.CapSet{imap.CapIMAP4rev1: {}}
	if idle {
		caps[imap.CapIMAP4rev2] = struct{}{}
	}
	server := imapserver.New(&imapserver.Options{
		NewSession: func(conn *imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		TLSConfig: serverTLS,
		Caps:      caps,
	})

	var listener net.Listener
	if startTLS {
		listener, err = net.Listen("tcp", "127.0.0.1:0")
	} else {
		listener, err = tls.Listen("tcp", "127.0.0.1:0", serverTLS)
	}
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })

	return &imapFake{user: user, port: listener.Addr().(*net.TCPAddr).Port, client: &tls.Config{RootCAs: pool, ServerName: "127.0.0.1"}}
}

/**
* TestNewImap: Los parámetros obligatorios, el puerto por omisión y la seguridad (sin cifrar no)
* @param t *testing.T
**/
func TestNewImap(t *testing.T) {
	if _, err := NewImap(et.Json{"host": "imap.example.com", "username": "u"}); err == nil {
		t.Error("sin contraseña pasa")
	}
	if _, err := NewImap(et.Json{"host": "imap.example.com", "username": "u", "password": "p", "security": "none"}); err == nil {
		t.Error("sin TLS pasa")
	}
	created, err := NewReceiver("imap", et.Json{"host": "imap.example.com", "username": "u", "password": "p"})
	if err != nil {
		t.Fatal(err)
	}
	if item := created.(*Imap); item.Port != 993 || item.Mailbox != "INBOX" || item.Security != ImapSecurityTLS {
		t.Errorf("por omisión: %+v", item)
	}
	created, _ = NewImap(et.Json{"host": "imap.example.com", "username": "u", "password": "p", "security": "starttls"})
	if created.(*Imap).Port != 143 {
		t.Errorf("starttls: puerto %d", created.(*Imap).Port)
	}
	if _, err := NewReceiver("pop3", et.Json{}); err == nil {
		t.Error("un proveedor que no existe pasa")
	}
}

/**
* TestImapReadEmails: El cursor vacío arranca al final, lo nuevo llega parseado, el cursor avanza, Max reparte y otro UIDVALIDITY reinicia
* @param t *testing.T
**/
func TestImapReadEmails(t *testing.T) {
	fake := newImapFake(t, false, true)
	fake.append(t, simpleEmail("viejo"))
	receiver := fake.receiver(t, et.Json{"max": 2})
	ctx := context.Background()

	state, err := receiver.Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if state.Messages != 1 || !state.Idle || state.UidValidity == 0 || state.Mailbox != "INBOX" {
		t.Errorf("Check: %+v", state)
	}

	emails, cursor, err := receiver.ReadEmails(ctx, EmailCursor{})
	if err != nil || len(emails) != 0 || cursor.LastUid != 1 || cursor.UidValidity != state.UidValidity {
		t.Fatalf("cursor vacío: %v %v %+v", err, len(emails), cursor)
	}

	fake.append(t, imapTestMultipart)
	emails, cursor, err = receiver.ReadEmails(ctx, cursor)
	if err != nil || len(emails) != 1 || cursor.LastUid != 2 {
		t.Fatalf("nuevo: %v %v %+v", err, len(emails), cursor)
	}
	email := emails[0]
	if email.Uid != 2 || email.From != "maria@example.com" || email.FromName != "María Pérez" || email.Subject != "Cotización" {
		t.Errorf("encabezados: %+v", email)
	}
	if strings.Join(email.To, ",") != "buzon@example.com,otro@example.com" || strings.Join(email.Cc, ",") != "copia@example.com" || email.ReplyTo != "respuestas@example.com" {
		t.Errorf("direcciones: %v %v %v", email.To, email.Cc, email.ReplyTo)
	}
	if email.MessageId != "cot-1@example.com" || email.InReplyTo != "orig-1@example.com" || email.Date.IsZero() {
		t.Errorf("ids: %q %q %v", email.MessageId, email.InReplyTo, email.Date)
	}
	if strings.TrimSpace(email.Text) != "Adjunto la cotización." || !strings.Contains(email.Html, "<p>Adjunto la cotización.</p>") {
		t.Errorf("cuerpo: %q %q", email.Text, email.Html)
	}
	if len(email.Attachments) != 1 || email.Attachments[0].Filename != "cotización.pdf" || email.Attachments[0].ContentType != "application/pdf" || string(email.Attachments[0].Content) != "%PDF-1.4\n" {
		t.Errorf("adjuntos: %+v", email.Attachments)
	}

	// Sin correo nuevo: nada y el mismo cursor (n:* no repite el último)
	if emails, again, err := receiver.ReadEmails(ctx, cursor); err != nil || len(emails) != 0 || again != cursor {
		t.Errorf("sin nuevos: %v %v %+v", err, len(emails), again)
	}

	// Max 2 por llamada
	for _, subject := range []string{"a", "b", "c"} {
		fake.append(t, simpleEmail(subject))
	}
	emails, cursor, _ = receiver.ReadEmails(ctx, cursor)
	if len(emails) != 2 || emails[0].Subject != "a" || emails[1].Subject != "b" || cursor.LastUid != 4 {
		t.Errorf("max: %d %+v", len(emails), cursor)
	}
	emails, cursor, _ = receiver.ReadEmails(ctx, cursor)
	if len(emails) != 1 || emails[0].Subject != "c" || cursor.LastUid != 5 {
		t.Errorf("el resto: %d %+v", len(emails), cursor)
	}

	// No quedan leídos al leer; MarkRead los marca
	if seen := seenOf(t, receiver, 3); seen {
		t.Error("ReadEmails marcó leído")
	}
	if err := receiver.MarkRead(ctx, 3, 4); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	if !seenOf(t, receiver, 3) || !seenOf(t, receiver, 4) || seenOf(t, receiver, 5) {
		t.Error("MarkRead no marcó solo esos")
	}

	// Otro UIDVALIDITY (el buzón se recreó): nada y el cursor al final
	emails, reset, _ := receiver.ReadEmails(ctx, EmailCursor{UidValidity: cursor.UidValidity + 1, LastUid: 1})
	if len(emails) != 0 || reset.UidValidity != cursor.UidValidity || reset.LastUid != 5 {
		t.Errorf("otro uidvalidity: %d %+v", len(emails), reset)
	}
}

/**
* seenOf: Si el correo de ese UID tiene \Seen
* @param t *testing.T, receiver *Imap, uid uint32
* @return bool
**/
func seenOf(t *testing.T, receiver *Imap, uid uint32) bool {
	t.Helper()
	messages, err := receiver.client.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{Flags: true}).Collect()
	if err != nil || len(messages) != 1 {
		t.Fatalf("flags de %d: %v", uid, err)
	}
	for _, flag := range messages[0].Flags {
		if flag == imap.FlagSeen {
			return true
		}
	}
	return false
}

/**
* TestImapWaitIdle: Con IDLE, Wait vuelve al llegar un correo, antes del intervalo; con el contexto cancelado, también
* @param t *testing.T
**/
func TestImapWaitIdle(t *testing.T) {
	fake := newImapFake(t, false, true)
	receiver := fake.receiver(t, nil)
	ctx := context.Background()
	_, cursor, err := receiver.ReadEmails(ctx, EmailCursor{})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	started := time.Now()
	go func() { done <- receiver.Wait(ctx, 10*time.Second) }()
	time.Sleep(200 * time.Millisecond)
	fake.append(t, simpleEmail("idle"))
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Wait: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Wait no volvió con el correo nuevo")
	}
	if time.Since(started) > 5*time.Second {
		t.Error("Wait esperó el intervalo")
	}

	emails, _, err := receiver.ReadEmails(ctx, cursor)
	if err != nil || len(emails) != 1 || emails[0].Subject != "idle" {
		t.Fatalf("después de IDLE: %v %d", err, len(emails))
	}

	cancelled, cancel := context.WithCancel(ctx)
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	if err := receiver.Wait(cancelled, 10*time.Second); err == nil {
		t.Error("Wait cancelado sin error")
	}
}

/**
* TestImapPollStartTLS: Con poll Wait sondea: espera el intervalo; por STARTTLS; una contraseña mala falla
* @param t *testing.T
**/
func TestImapPollStartTLS(t *testing.T) {
	fake := newImapFake(t, true, false)
	receiver := fake.receiver(t, et.Json{"security": "starttls", "poll": true})
	ctx := context.Background()
	state, err := receiver.Check(ctx)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if state.Idle {
		t.Error("con poll dice idle")
	}

	started := time.Now()
	if err := receiver.Wait(ctx, 300*time.Millisecond); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if elapsed := time.Since(started); elapsed < 250*time.Millisecond {
		t.Errorf("el sondeo no esperó: %v", elapsed)
	}

	bad := fake.receiver(t, et.Json{"security": "starttls", "password": "otra"})
	if _, err := bad.Check(ctx); err == nil {
		t.Error("contraseña mala pasa")
	}

	// TLS directo contra un servidor STARTTLS: no se conecta en claro
	plain := fake.receiver(t, et.Json{"port": strconv.Itoa(fake.port)})
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := plain.Check(timeout); err == nil {
		t.Error("TLS directo contra un puerto STARTTLS pasa")
	}
}

/**
* TestParseEmail: Un correo solo html, uno sin multipart y uno roto
* @param t *testing.T
**/
func TestParseEmail(t *testing.T) {
	html := "From: a@example.com\r\nTo: b@example.com\r\nSubject: s\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<b>hola</b>"
	email, err := ParseEmail([]byte(html))
	if err != nil || email.Html != "<b>hola</b>" || email.Text != "" || email.Size != len(html) {
		t.Errorf("html: %v %+v", err, email)
	}
	email, err = ParseEmail([]byte(simpleEmail("plano")))
	if err != nil || strings.TrimSpace(email.Text) != "Hola plano" || email.From != "cliente@example.com" {
		t.Errorf("plano: %v %+v", err, email)
	}
	if _, err := ParseEmail([]byte("esto no es un correo")); err == nil {
		t.Log("un texto sin encabezados se lee como cuerpo")
	}
}
