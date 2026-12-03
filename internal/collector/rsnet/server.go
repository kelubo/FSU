package rsnet

import (
	"bytes"
	"io"
	"log"
	"net"
	"sync"
)

// Handler 处理解析后的实时数据。
type Handler interface {
	OnRealtime(*RealtimeData)
}

// HandlerFunc 将普通函数适配为 Handler。
type HandlerFunc func(*RealtimeData)

// OnRealtime 实现 Handler 接口。
func (f HandlerFunc) OnRealtime(rt *RealtimeData) { f(rt) }

// Server 是 rsnet 设备接入服务端：设备作为 TCP 客户端主动连接并上送数据。
// 相比 Java SDK（每次读取都当作单帧处理、不做粘包重组），
// 本实现按流式切帧（重同步 0x68、依据 data[9] 计算帧长）更加健壮。
type Server struct {
	addr     string
	handler  Handler
	listener net.Listener

	mu      sync.Mutex
	conns   map[int]net.Conn // deviceID → 连接
	wg      sync.WaitGroup
	running bool
}

// NewServer 创建 rsnet 服务端；addr 形如 ":2404"。
func NewServer(addr string, handler Handler) *Server {
	return &Server{addr: addr, handler: handler, conns: make(map[int]net.Conn)}
}

// Start 开始监听。
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.running = true
	s.mu.Unlock()
	s.wg.Add(1)
	go s.acceptLoop(ln)
	return nil
}

func (s *Server) acceptLoop(ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer s.removeConn(conn)
	defer conn.Close()

	buf := make([]byte, 0, maxFrameLen)
	tmp := make([]byte, 1024)
	for {
		n, err := conn.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			var ok bool
			buf, ok = s.processBuffer(conn, buf)
			if !ok {
				return
			}
		}
		if err != nil {
			if err != io.EOF {
				log.Printf("rsnet: 读取连接失败: %v", err)
			}
			return
		}
	}
}

// processBuffer 从缓冲区中切出完整帧并逐帧处理，返回剩余缓冲与连接是否继续。
func (s *Server) processBuffer(conn net.Conn, buf []byte) ([]byte, bool) {
	for {
		idx := bytes.IndexByte(buf, frameHead)
		if idx < 0 {
			return buf[:0], true
		}
		if idx > 0 {
			buf = buf[idx:]
		}
		if len(buf) < headerLen {
			return buf, true
		}
		total := frameLength(buf)
		if total < headerLen+2 || total > maxFrameLen {
			buf = buf[1:]
			continue
		}
		if len(buf) < total {
			return buf, true
		}
		frame := make([]byte, total)
		copy(frame, buf[:total])
		buf = buf[total:]
		if !s.processFrame(conn, frame) {
			return buf, false
		}
	}
}

func (s *Server) processFrame(conn net.Conn, frame []byte) bool {
	mark := decodeMark(frame)
	if !knownMark(mark) {
		log.Printf("rsnet: 收到未知帧标记 %04X，关闭连接 %s", mark, conn.RemoteAddr())
		return false
	}
	if !verifyFrame(frame) {
		log.Printf("rsnet: 帧校验失败（mark=%04X），仍继续处理", mark)
	}
	if ackableMark(mark) {
		if ack, ok := buildAck(frame); ok {
			if _, err := conn.Write(ack); err != nil {
				log.Printf("rsnet: 发送应答失败: %v", err)
				return false
			}
		}
	}
	if id, ok := frameDeviceID(frame); ok {
		s.registerConn(id, conn)
	}
	if mark == markRealtime && s.handler != nil {
		if rt, ok := decodeRealtime(frame); ok {
			s.handler.OnRealtime(rt)
		}
	}
	return true
}

// frameDeviceID 从帧尾提取设备编号（帧尾前第 6..3 字节）。
func frameDeviceID(frame []byte) (int, bool) {
	if len(frame) < 6 {
		return 0, false
	}
	return decodeDeviceID(frame[len(frame)-6 : len(frame)-2])
}

// registerConn 登记设备连接；同设备新连接到来时关闭旧连接。
func (s *Server) registerConn(deviceID int, conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.conns[deviceID]; ok && old != conn {
		old.Close()
	}
	s.conns[deviceID] = conn
}

func (s *Server) removeConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.conns {
		if c == conn {
			delete(s.conns, id)
		}
	}
}

// Stop 停止监听并关闭所有连接。
func (s *Server) Stop() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	ln := s.listener
	s.listener = nil
	conns := make([]net.Conn, 0, len(s.conns))
	for _, c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()

	if ln != nil {
		ln.Close()
	}
	for _, c := range conns {
		c.Close()
	}
	s.wg.Wait()
}
