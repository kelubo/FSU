package modbus

import (
	"bytes"
	"time"

	"github.com/tarm/serial"
)

// Client Modbus RTU客户端
type Client struct {
	port        *serial.Port
	baudRate    int
	dataBits    int
	stopBits    int
	parity      string
	timeout     time.Duration
	retryCount  int
}

// ClientConfig Modbus客户端配置
type ClientConfig struct {
	Port        string
	BaudRate    int
	DataBits    int
	StopBits    int
	Parity      string
	Timeout     time.Duration
	RetryCount  int
}

// NewClient 创建新的Modbus客户端
func NewClient(config ClientConfig) (*Client, error) {
	parity := serial.ParityNone
	switch config.Parity {
	case "N":
		parity = serial.ParityNone
	case "O":
		parity = serial.ParityOdd
	case "E":
		parity = serial.ParityEven
	}

	stopBits := serial.Stop1
	if config.StopBits == 2 {
		stopBits = serial.Stop2
	}

	portConfig := &serial.Config{
		Name:        config.Port,
		Baud:        config.BaudRate,
		Size:        byte(config.DataBits),
		StopBits:    stopBits,
		Parity:      parity,
		ReadTimeout: config.Timeout,
	}

	port, err := serial.OpenPort(portConfig)
	if err != nil {
		return nil, err
	}

	return &Client{
		port:        port,
		baudRate:    config.BaudRate,
		dataBits:    config.DataBits,
		stopBits:    config.StopBits,
		parity:      config.Parity,
		timeout:     config.Timeout,
		retryCount:  config.RetryCount,
	}, nil
}

// Close 关闭客户端连接
func (c *Client) Close() error {
	if c.port != nil {
		return c.port.Close()
	}
	return nil
}

// ReadHoldingRegisters 读取保持寄存器
func (c *Client) ReadHoldingRegisters(slaveID byte, address uint16, quantity uint16) ([]uint16, error) {
	request := ReadHoldingRegistersRequest(slaveID, address, quantity)
	return c.sendRequest(request, slaveID)
}

// ReadInputRegisters 读取输入寄存器
func (c *Client) ReadInputRegisters(slaveID byte, address uint16, quantity uint16) ([]uint16, error) {
	request := ReadInputRegistersRequest(slaveID, address, quantity)
	return c.sendRequest(request, slaveID)
}

// WriteSingleRegister 写入单个寄存器
func (c *Client) WriteSingleRegister(slaveID byte, address uint16, value uint16) error {
	request := WriteSingleRegisterRequest(slaveID, address, value)
	_, err := c.sendRequest(request, slaveID)
	return err
}

// sendRequest 发送请求并处理响应
func (c *Client) sendRequest(request []byte, slaveID byte) ([]uint16, error) {
	// 清空缓冲区
	c.flushBuffer()

	// 发送请求
	_, err := c.port.Write(request)
	if err != nil {
		return nil, err
	}

	// 读取响应
	response, err := c.readResponse()
	if err != nil {
		return nil, err
	}

	// 解析响应
	frame, err := ParseRTUFrame(response)
	if err != nil {
		return nil, err
	}

	// 验证从站ID
	if frame.SlaveID != slaveID {
		return nil, ErrInvalidResponse
	}

	// 解析寄存器数据
	registers, err := ParseReadRegistersResponse(frame)
	if err != nil {
		return nil, err
	}

	return registers, nil
}

// readResponse 读取响应数据
func (c *Client) readResponse() ([]byte, error) {
	buffer := &bytes.Buffer{}
	startTime := time.Now()

	for time.Since(startTime) < c.timeout {
		// 读取数据
		buf := make([]byte, 256)
		n, err := c.port.Read(buf)
		if err != nil {
			return nil, err
		}

		if n > 0 {
			buffer.Write(buf[:n])
			
			// 检查是否完整的帧
			if c.isCompleteFrame(buffer.Bytes()) {
				return buffer.Bytes(), nil
			}
		}

		time.Sleep(10 * time.Millisecond)
	}

	return nil, ErrTimeout
}

// isCompleteFrame 检查是否为完整的帧
func (c *Client) isCompleteFrame(data []byte) bool {
	if len(data) < 4 {
		return false
	}

	// 根据功能码确定数据长度
	functionCode := data[1]
	
	// 异常响应
	if functionCode&0x80 != 0 {
		return len(data) >= 5
	}

	// 正常响应
	switch functionCode {
	case FunctionCodeReadCoils, FunctionCodeReadDiscreteInputs:
		if len(data) < 3 {
			return false
		}
		byteCount := data[2]
		return len(data) >= 3+int(byteCount)+2
	case FunctionCodeReadHoldingRegisters, FunctionCodeReadInputRegisters:
		if len(data) < 3 {
			return false
		}
		byteCount := data[2]
		return len(data) >= 3+int(byteCount)+2
	case FunctionCodeWriteSingleCoil, FunctionCodeWriteSingleRegister:
		return len(data) >= 6
	case FunctionCodeWriteMultipleCoils, FunctionCodeWriteMultipleRegisters:
		return len(data) >= 6
	default:
		return false
	}
}

// flushBuffer 清空缓冲区
func (c *Client) flushBuffer() error {
	buf := make([]byte, 256)
	for {
		n, err := c.port.Read(buf)
		if err != nil || n == 0 {
			break
		}
	}
	return nil
}
