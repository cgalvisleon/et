package senders

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// Imap: un buzón IMAP con TLS (github.com/emersion/go-imap/v2). Sus parámetros: host, port (993 con security tls, 143 con
// starttls), security (tls por omisión o starttls; sin cifrar no se conecta), username, password, mailbox (INBOX por
// omisión) y poll (true: sondea aunque el servidor tenga IDLE). Una conexión: se abre en la primera llamada y se vuelve a abrir si se cayó. TLSConfig solo lo cambian las
// pruebas (un certificado propio)
type Imap struct {
	Host      string
	Port      int
	Security  string
	Username  string
	Password  string
	Mailbox   string
	Max       int
	Poll      bool
	TLSConfig *tls.Config
	client    *imapclient.Client
	selected  *imap.SelectData
	news      chan struct{}
}

// Los modos de conexión de un buzón IMAP
const (
	ImapSecurityTLS      = "tls"
	ImapSecurityStartTLS = "starttls"
)

// ImapReadMax: los correos que entrega a lo sumo un ReadEmails (el resto en la llamada siguiente)
const ImapReadMax = 50

// imapDialTimeout: lo que se espera la conexión y el saludo del servidor
const imapDialTimeout = 30 * time.Second

/**
* NewImap: El buzón IMAP con sus parámetros (no se conecta todavía)
* @param params et.Json
* @return Receiver, error
**/
func NewImap(params et.Json) (Receiver, error) {
	result := &Imap{
		Host:     params.TrimString("host"),
		Port:     params.Int("port"),
		Security: cmp.Or(params.TrimString("security"), ImapSecurityTLS),
		Username: params.TrimString("username"),
		Password: params.Str("password"),
		Mailbox:  cmp.Or(params.TrimString("mailbox"), "INBOX"),
		Max:      cmp.Or(params.Int("max"), ImapReadMax),
		Poll:     params.Bool("poll"),
		news:     make(chan struct{}, 1),
	}
	if !slices.Contains([]string{ImapSecurityTLS, ImapSecurityStartTLS}, result.Security) {
		return nil, fmt.Errorf(MSG_IMAP_SECURITY, result.Security)
	}
	if result.Port == 0 {
		result.Port = 993
		if result.Security == ImapSecurityStartTLS {
			result.Port = 143
		}
	}
	if result.Host == "" || result.Username == "" || result.Password == "" {
		return nil, errors.New(MSG_IMAP_CONFIG)
	}

	return result, nil
}

/**
* connect: Abre la conexión (TLS o STARTTLS), entra y abre el buzón si no lo está; ctx cancelado cierra la conexión
* @param ctx context.Context
* @return error
**/
func (s *Imap) connect(ctx context.Context) error {
	if s.client != nil {
		select {
		case <-s.client.Closed():
			s.client, s.selected = nil, nil
		default:
			return nil
		}
	}

	tlsConfig := s.TLSConfig
	if tlsConfig == nil {
		tlsConfig = &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}
	}
	options := &imapclient.Options{
		TLSConfig: tlsConfig,
		Dialer:    &net.Dialer{Timeout: imapDialTimeout},
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{
			Mailbox: func(data *imapclient.UnilateralDataMailbox) {
				if data.NumMessages != nil {
					s.signal()
				}
			},
		},
	}

	address := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	var client *imapclient.Client
	var err error
	if s.Security == ImapSecurityStartTLS {
		client, err = imapclient.DialStartTLS(address, options)
	} else {
		client, err = imapclient.DialTLS(address, options)
	}
	if err != nil {
		return err
	}

	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	if err := client.WaitGreeting(); err != nil {
		client.Close()
		return err
	}
	if err := client.Login(s.Username, s.Password).Wait(); err != nil {
		client.Close()
		return err
	}
	selected, err := client.Select(s.Mailbox, &imap.SelectOptions{ReadOnly: false}).Wait()
	if err != nil {
		client.Close()
		return err
	}

	s.client, s.selected = client, selected
	return nil
}

/**
* signal: Avisa a Wait que llegó correo (sin bloquear al cliente IMAP)
**/
func (s *Imap) signal() {
	select {
	case s.news <- struct{}{}:
	default:
	}
}

/**
* idle: Si se espera con IDLE: el servidor avisa de los correos nuevos (IDLE o IMAP4rev2) y no se pidió sondear (poll)
* @return bool
**/
func (s *Imap) idle() bool {
	return !s.Poll && s.client != nil && s.client.Caps().Has(imap.CapIdle)
}

/**
* Check: Se conecta, entra y abre el buzón; responde su estado
* @param ctx context.Context
* @return MailboxState, error
**/
func (s *Imap) Check(ctx context.Context) (MailboxState, error) {
	if err := s.connect(ctx); err != nil {
		return MailboxState{}, err
	}

	return MailboxState{
		Mailbox:     s.Mailbox,
		Messages:    s.selected.NumMessages,
		UidNext:     uint32(s.selected.UIDNext),
		UidValidity: s.selected.UIDValidity,
		Idle:        s.idle(),
	}, nil
}

/**
* ReadEmails: Los correos con UID mayor que cursor.LastUid (a lo sumo Max, en orden de UID; se leen con BODY.PEEK: no quedan leídos) y el cursor hasta el
* último entregado. Un cursor vacío o de otro UIDVALIDITY no entrega nada y pone el cursor al final del buzón (UIDNEXT - 1). Un correo que no se puede
* parsear sale con lo que se pudo leer
* @param ctx context.Context, cursor EmailCursor
* @return []InboundEmail, EmailCursor, error
**/
func (s *Imap) ReadEmails(ctx context.Context, cursor EmailCursor) ([]InboundEmail, EmailCursor, error) {
	if err := s.connect(ctx); err != nil {
		return nil, cursor, err
	}
	stop := context.AfterFunc(ctx, func() { s.client.Close() })
	defer stop()

	// Sin cursor de este buzón: desde lo que llegue ahora (el estado se pide de nuevo: UIDNEXT del SELECT puede ser viejo)
	if cursor.UidValidity == 0 || cursor.UidValidity != s.selected.UIDValidity {
		status, err := s.client.Status(s.Mailbox, &imap.StatusOptions{UIDNext: true, UIDValidity: true}).Wait()
		if err != nil {
			return nil, cursor, err
		}
		next := uint32(1)
		if status.UIDNext > 0 {
			next = uint32(status.UIDNext)
		}
		return []InboundEmail{}, EmailCursor{UidValidity: status.UIDValidity, LastUid: next - 1}, nil
	}

	var set imap.UIDSet
	set.AddRange(imap.UID(cursor.LastUid+1), 0)
	data, err := s.client.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
	if err != nil {
		return nil, cursor, err
	}

	// n:* trae el último aunque n sea mayor: solo los que pasan del cursor
	uids := []imap.UID{}
	for _, uid := range data.AllUIDs() {
		if uint32(uid) > cursor.LastUid {
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	if len(uids) > s.Max {
		uids = uids[:s.Max]
	}
	if len(uids) == 0 {
		return []InboundEmail{}, cursor, nil
	}

	section := &imap.FetchItemBodySection{Peek: true}
	messages, err := s.client.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
	if err != nil {
		return nil, cursor, err
	}
	slices.SortFunc(messages, func(a, b *imapclient.FetchMessageBuffer) int { return cmp.Compare(a.UID, b.UID) })

	result := []InboundEmail{}
	next := cursor
	for _, message := range messages {
		email, err := ParseEmail(message.FindBodySection(section))
		if err != nil {
			email.Subject = cmp.Or(email.Subject, err.Error())
		}
		email.Uid = uint32(message.UID)
		result = append(result, email)
		next.LastUid = max(next.LastUid, uint32(message.UID))
	}

	return result, next, nil
}

/**
* MarkRead: Marca leídos (\Seen) esos UIDs
* @param ctx context.Context, uids ...uint32
* @return error
**/
func (s *Imap) MarkRead(ctx context.Context, uids ...uint32) error {
	if len(uids) == 0 {
		return nil
	}
	if err := s.connect(ctx); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { s.client.Close() })
	defer stop()

	set := imap.UIDSet{}
	for _, uid := range uids {
		set.AddNum(imap.UID(uid))
	}
	return s.client.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen}}, nil).Close()
}

/**
* Wait: Espera correo nuevo: con IDLE hasta que el servidor avise (EXISTS) o pase interval; sin IDLE (o sin conexión), interval. Un aviso que llegó antes
* (en un FETCH o un SEARCH) vuelve enseguida
* @param ctx context.Context, interval time.Duration
* @return error
**/
func (s *Imap) Wait(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()

	if err := s.connect(ctx); err != nil || !s.idle() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return err
		}
	}

	select {
	case <-s.news:
		return nil
	default:
	}

	command, err := s.client.Idle()
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-s.news:
	case <-s.client.Closed():
	}
	if err := command.Close(); err != nil {
		return err
	}
	if err := command.Wait(); err != nil {
		return err
	}

	return ctx.Err()
}

/**
* Close: Sale del buzón y cierra la conexión
* @return error
**/
func (s *Imap) Close() error {
	if s.client == nil {
		return nil
	}
	client := s.client
	s.client, s.selected = nil, nil
	client.Logout().Wait()

	return client.Close()
}
