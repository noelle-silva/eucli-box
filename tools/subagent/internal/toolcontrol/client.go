package toolcontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

type Client struct {
	conn      net.Conn
	token     string
	decoder   *json.Decoder
	encoder   *json.Encoder
	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}

	pendingMu sync.Mutex
	pending   map[string]chan Message

	reportMu   sync.Mutex
	reportSeq  uint64
	reportSize uint64
}

func Connect(ctx context.Context, address string, token string) (*Client, error) {
	if address == "" || token == "" {
		return nil, errors.New("tool control address and token are required")
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("connect tool control: %w", err)
	}
	client := &Client{conn: conn, token: token, decoder: json.NewDecoder(conn), encoder: json.NewEncoder(conn), done: make(chan struct{}), pending: map[string]chan Message{}}
	if err := setConnectionDeadline(conn, ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := client.write(Message{Version: ProtocolVersion, Type: MessageHello, Token: token}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write tool control hello: %w", err)
	}
	return client, nil
}

func (c *Client) WaitReady(ctx context.Context) error {
	if c == nil || c.conn == nil || c.decoder == nil {
		return errors.New("tool control client is not initialized")
	}
	message, err := decodeWithContext(ctx, c.conn, c.decoder)
	if err != nil {
		return fmt.Errorf("read tool control ready: %w", err)
	}
	if err := validateReady(message, c.token); err != nil {
		return err
	}
	return c.conn.SetDeadline(time.Time{})
}

func (c *Client) Serve(ctx context.Context) error {
	if c == nil || c.conn == nil || c.decoder == nil {
		return errors.New("tool control client is not initialized")
	}
	for {
		message, err := decodeWithContext(ctx, c.conn, c.decoder)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch message.Type {
		case MessagePing:
			if err := validatePing(message, c.token); err != nil {
				return err
			}
			if err := c.write(Message{Version: ProtocolVersion, Type: MessagePong, Token: c.token, Sequence: message.Sequence}); err != nil {
				return err
			}
		case MessageCapabilityResponse:
			if err := c.dispatchCapabilityResponse(message); err != nil {
				return err
			}
		default:
			return errInvalidMessage
		}
	}
}

// Request 向宿主发出一次运行时能力请求并等待响应。
// 等待由调用方上下文控制；通道关闭或上下文结束时返回错误。
func (c *Client) Request(ctx context.Context, capability string, access string, payload any) (CapabilityResult, error) {
	if c == nil || c.conn == nil || c.encoder == nil {
		return CapabilityResult{}, errors.New("tool control client is closed")
	}
	var encoded json.RawMessage
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return CapabilityResult{}, fmt.Errorf("encode capability request: %w", err)
		}
		encoded = raw
	}
	requestID, err := newToken()
	if err != nil {
		return CapabilityResult{}, err
	}
	waiter := make(chan Message, 1)
	c.pendingMu.Lock()
	c.pending[requestID] = waiter
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, requestID)
		c.pendingMu.Unlock()
	}()
	message := Message{Version: ProtocolVersion, Type: MessageCapabilityRequest, Token: c.token, RequestID: requestID, Capability: capability, Access: access, Payload: encoded}
	if err := c.write(message); err != nil {
		return CapabilityResult{}, fmt.Errorf("write capability request: %w", err)
	}
	select {
	case response := <-waiter:
		return CapabilityResult{Status: response.Status, Error: response.Error, Payload: response.Payload}, nil
	case <-ctx.Done():
		return CapabilityResult{}, ctx.Err()
	case <-c.done:
		return CapabilityResult{}, errors.New("tool control client is closed")
	}
}

// Report 把一段实时进度交给宿主：控制通道上的单向消息，
// 序列号在这里自增，业务侧只说「要报这一段」。
// 宿主把它转成界面上的过程进展；工具意外终止时，最后一份尾窗
// 会成为「已经产出过什么」的证据留在结果里。
func (c *Client) Report(preview string) error {
	if c == nil || c.conn == nil || c.encoder == nil {
		return errors.New("tool control client is closed")
	}
	c.reportMu.Lock()
	c.reportSeq++
	sequence := c.reportSeq
	c.reportSize += uint64(len(preview))
	total := c.reportSize
	c.reportMu.Unlock()
	return c.write(Message{
		Version:  ProtocolVersion,
		Type:     MessageOutputUpdate,
		Token:    c.token,
		Sequence: sequence,
		Update:   &OutputUpdate{Bytes: total, Preview: preview},
	})
}

// dispatchCapabilityResponse 把宿主的能力响应交给等待中的请求；
// 已超时或未知请求的迟到响应直接忽略，不视为协议损坏。
func (c *Client) dispatchCapabilityResponse(message Message) error {
	if err := validateCapabilityResponse(message, c.token); err != nil {
		return err
	}
	c.pendingMu.Lock()
	waiter := c.pending[message.RequestID]
	c.pendingMu.Unlock()
	if waiter == nil {
		return nil
	}
	select {
	case waiter <- message:
	default:
	}
	return nil
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		if c.conn != nil {
			err = c.conn.Close()
		}
	})
	return err
}

func (c *Client) write(message Message) error {
	if c.conn == nil || c.encoder == nil {
		return errors.New("tool control client is closed")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	if err := c.encoder.Encode(message); err != nil {
		return err
	}
	return c.conn.SetWriteDeadline(time.Time{})
}
