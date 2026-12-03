package plugin

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

var errNotConnected = errors.New("plugin: 未连接到 fsu-core")

// Client 是驱动进程侧与 fsu-core 的连接。
type Client struct {
	socket string
	source string

	mu   sync.Mutex
	conn net.Conn
	w    *bufio.Writer
}

// Dial 连接 fsu-core 的插件套接字。core 尚未就绪时按固定间隔重试，
// timeout <= 0 表示只尝试一次。
func Dial(socket, source string, timeout time.Duration) (*Client, error) {
	c := &Client{socket: socket, source: source}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		if err := c.connect(); err == nil {
			return c, nil
		} else {
			lastErr = err
		}
		if timeout <= 0 || time.Now().After(deadline) {
			return nil, fmt.Errorf("连接 %s 失败: %w", socket, lastErr)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (c *Client) connect() error {
	conn, err := net.Dial("unix", c.socket)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.conn = conn
	c.w = bufio.NewWriter(conn)
	c.mu.Unlock()
	return c.send(Message{Type: TypeHello, Source: c.source, Version: protocolVersion})
}

// SendSample 上报一条采样；写失败时自动重连并重试一次。
func (c *Client) SendSample(s Sample) error {
	if s.Timestamp.IsZero() {
		s.Timestamp = time.Now()
	}
	m := Message{Type: TypeSample, Source: c.source, Sample: &s}
	if err := c.send(m); err == nil {
		return nil
	}
	if err := c.connect(); err != nil {
		return err
	}
	return c.send(m)
}

// SendStatus 上报驱动状态；写失败时自动重连并重试一次。
func (c *Client) SendStatus(state, message string) error {
	m := Message{Type: TypeStatus, Source: c.source, Status: &Status{State: state, Message: message}}
	if err := c.send(m); err == nil {
		return nil
	}
	if err := c.connect(); err != nil {
		return err
	}
	return c.send(m)
}

func (c *Client) send(m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.w == nil {
		return errNotConnected
	}
	if _, err := c.w.Write(b); err != nil {
		c.resetLocked()
		return err
	}
	if err := c.w.WriteByte('\n'); err != nil {
		c.resetLocked()
		return err
	}
	if err := c.w.Flush(); err != nil {
		c.resetLocked()
		return err
	}
	return nil
}

// resetLocked 关闭并清空连接，调用方须持有 c.mu。
func (c *Client) resetLocked() {
	if c.conn != nil {
		c.conn.Close()
	}
	c.conn = nil
	c.w = nil
}

// Close 关闭连接。
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.w = nil
	return err
}
