package sse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Broker forwards task events to local SSE listeners and other API processes.
type Broker struct {
	mu      sync.RWMutex
	subs    map[string]map[chan []byte]struct{}
	redis   *redis.Client
	channel string
	source  string
}

func NewBroker() *Broker {
	return &Broker{subs: make(map[string]map[chan []byte]struct{})}
}

type jobEvent struct {
	Source  string
	UserID  string
	Payload json.RawMessage
}

// UseRedis attaches one Redis subscription per API process. Including the
// logical database in the channel keeps separate deployments from sharing events.
func (b *Broker) UseRedis(ctx context.Context, client *redis.Client) {
	if client == nil {
		return
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	b.source = hex.EncodeToString(id[:])
	b.redis = client
	b.channel = "qianfilm:job-events:" + strconv.Itoa(client.Options().DB)
	sub := client.Subscribe(ctx, b.channel)
	messages := sub.Channel()
	go func() {
		defer sub.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case message, ok := <-messages:
				if !ok {
					return
				}
				var event jobEvent
				if json.Unmarshal([]byte(message.Payload), &event) == nil && event.Source != b.source && event.UserID != "" {
					b.publishLocal(event.UserID, event.Payload)
				}
			}
		}
	}()
}

// Subscribe 注册订阅者，返回接收管道与取消函数（取消必须调用以防泄漏）。
func (b *Broker) Subscribe(ownerID string) (<-chan []byte, func()) {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	if b.subs[ownerID] == nil {
		b.subs[ownerID] = make(map[chan []byte]struct{})
	}
	b.subs[ownerID][ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if set, ok := b.subs[ownerID]; ok {
			delete(set, ch)
			if len(set) == 0 {
				delete(b.subs, ownerID)
			}
		}
		b.mu.Unlock()
	}
}

// Publish 向某用户的所有订阅者推送。慢消费者直接跳过，绝不阻塞 worker。
func (b *Broker) Publish(ownerID string, payload []byte) {
	b.publishLocal(ownerID, payload)
	if b.redis == nil {
		return
	}
	data, err := json.Marshal(jobEvent{Source: b.source, UserID: ownerID, Payload: payload})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_ = b.redis.Publish(ctx, b.channel, data).Err()
}

func (b *Broker) publishLocal(ownerID string, payload []byte) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs[ownerID] {
		select {
		case ch <- payload:
		default:
		}
	}
}
