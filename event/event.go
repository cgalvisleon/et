package event

import (
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/cgalvisleon/et/et"
	"github.com/cgalvisleon/et/logs"
	"github.com/cgalvisleon/et/msg"
	"github.com/cgalvisleon/et/utility"
	"github.com/nats-io/nats.go"
)

/**
* Conn: The NATS connection of the package plus its id, one subscription per channel (Subscribe, Queue, Stack) and
* one per key (SubscribeWith, QueueWith, StackWith), kept apart so a key never takes the place of a channel.
**/
type Conn struct {
	*nats.Conn
	id     string
	events map[string]*nats.Subscription
	keyed  map[string]*nats.Subscription
	mutex  *sync.RWMutex
}

type Params struct {
	Host     string
	User     string
	Password string
	Token    string // authorization token (servers with token auth); used instead of User/Password
}

/**
* asyncMsg holds a channel name and payload for non-blocking publish operations.
**/
type asyncMsg struct {
	channel string
	data    et.Json
}

// asyncPublishBufSize is the capacity of the fire-and-forget publish channel.
const asyncPublishBufSize = 256

var (
	packageName    = "event"
	conn           *Conn
	oS             = ""
	hostName       string
	asyncPublishCh = make(chan asyncMsg, asyncPublishBufSize)
)

func init() {
	oS = runtime.GOOS
	hostName, _ = os.Hostname()
	go func() {
		for m := range asyncPublishCh {
			publish(m.channel, m.data)
		}
	}()
}

/**
* LoadTo: Opens the NATS connection from NATS_HOST, NATS_USER and NATS_PASSWORD.
* @return *Conn, error
**/
func LoadTo(params Params) (*Conn, error) {
	if !slices.Contains([]string{"linux", "darwin", "windows"}, oS) {
		return nil, logs.Alertf(MSG_UNSUPPORTED_OS, oS)
	}

	if !utility.ValidStr(params.Host, 0, []string{}) {
		return nil, logs.Alertf(msg.MSG_ATRIB_REQUIRED, "host")
	}

	opts := []nats.Option{
		nats.UserInfo(params.User, params.Password),
		nats.Token(params.Token),
		nats.ReconnectWait(2 * time.Second),
		nats.MaxReconnects(-1),
		nats.ReconnectHandler(func(nc *nats.Conn) {
			logs.Logf(packageName, `Reconnected host:%s`, params.Host)
		}),
		nats.ClosedHandler(func(nc *nats.Conn) {
			logs.Logf(packageName, `Closed host:%s`, params.Host)
		}),
	}
	client, err := nats.Connect(params.Host, opts...)
	if err != nil {
		return nil, err
	}

	logs.Logf("nats", `Connected host:%s`, params.Host)

	return &Conn{
		id:     utility.UUID(),
		Conn:   client,
		events: map[string]*nats.Subscription{},
		keyed:  map[string]*nats.Subscription{},
		mutex:  &sync.RWMutex{},
	}, nil
}

/**
* Close unsubscribes all active subscriptions (by channel and by key) and closes the NATS connection.
**/
func (s *Conn) Close() {
	s.mutex.Lock()
	for _, sub := range s.events {
		sub.Unsubscribe()
	}
	for _, sub := range s.keyed {
		sub.Unsubscribe()
	}
	s.events = map[string]*nats.Subscription{}
	s.keyed = map[string]*nats.Subscription{}
	s.mutex.Unlock()

	s.Conn.Close()

	logs.Log(packageName, `Disconnect...`)
}

/**
* HealthCheck
* @return bool
**/
func (s *Conn) HealthCheck() bool {
	return s.IsConnected()
}
