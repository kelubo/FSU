package modbus

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// 功能码定义
const (
	FunctionCodeReadCoils              = 0x01 // 读取线圈状态
	FunctionCodeReadDiscreteInputs      = 0x02 // 读取离散输入
	FunctionCodeReadHoldingRegisters    = 0x03 // 读取保持寄存器
	FunctionCodeReadInputRegisters      = 0x04 // 读取输入寄存器
	FunctionCodeWriteSingleCoil         = 0x05 // 写入单个线圈
	FunctionCodeWriteSingleRegister     = 0x06 // 写入单个寄存器
	FunctionCodeWriteMultipleCoils      = 0x0F // 写入多个线圈
	FunctionCodeWriteMultipleRegisters  = 0x10 // 写入多个寄存器
)

// 异常码定义
var (
	ErrIllegalFunction     = errors.New("illegal function")
	ErrIllegalDataAddress  = errors.New("illegal data address")
	ErrIllegalDataValue    = errors.New("illegal data value")
	ErrSlaveDeviceFailure  = errors.New("slave device failure")
	ErrAcknowledge         = errors.New("acknowledge")
	ErrSlaveDeviceBusy     = errors.New("slave device busy")
	ErrMemoryParityError   = errors.New("memory parity error")
	ErrGatewayPathUnavailable = errors.New("gateway path unavailable")
	ErrGatewayTargetDeviceFailedToRespond = errors.New("gateway target device failed to respond")
	ErrInvalidResponse     = errors.New("invalid response")
	ErrChecksumMismatch    = errors.New("checksum mismatch")
	ErrTimeout             = errors.New("timeout")
)

// RTUFrame Modbus RTU帧

type RTUFrame struct {
	SlaveID     byte
	FunctionCode byte
	Data        []byte
	CRC         uint16
}

// BuildRTUFrame 构建Modbus RTU请求帧
func BuildRTUFrame(slaveID, functionCode byte, data []byte) []byte {
	buffer := &bytes.Buffer{}
	buffer.WriteByte(slaveID)
	buffer.WriteByte(functionCode)
	if data != nil {
		buffer.Write(data)
	}
	
	// 计算CRC
	crc := CalculateCRC(buffer.Bytes())
	crcBytes := make([]byte, 2)
	binary.LittleEndian.PutUint16(crcBytes, crc)
	buffer.Write(crcBytes)
	
	return buffer.Bytes()
}

// ParseRTUFrame 解析Modbus RTU响应帧
func ParseRTUFrame(data []byte) (*RTUFrame, error) {
	if len(data) < 4 {
		return nil, ErrInvalidResponse
	}
	
	slaveID := data[0]
	functionCode := data[1]
	
	// 检查是否为异常响应
	if functionCode&0x80 != 0 {
		if len(data) < 5 {
			return nil, ErrInvalidResponse
		}
		exceptionCode := data[2]
		return nil, getExceptionError(exceptionCode)
	}
	
	// 验证CRC（CRC 低字节在前）
	if !CheckCRC(data) {
		return nil, ErrChecksumMismatch
	}
	expectedCRC := binary.LittleEndian.Uint16(data[len(data)-2:])
	
	frameData := data[2 : len(data)-2]
	
	return &RTUFrame{
		SlaveID:     slaveID,
		FunctionCode: functionCode,
		Data:        frameData,
		CRC:         expectedCRC,
	}, nil
}

// ReadHoldingRegistersRequest 构建读取保持寄存器请求
func ReadHoldingRegistersRequest(slaveID byte, address, quantity uint16) []byte {
	data := make([]byte, 4)
	binary.BigEndian.PutUint16(data[0:2], address)
	binary.BigEndian.PutUint16(data[2:4], quantity)
	return BuildRTUFrame(slaveID, FunctionCodeReadHoldingRegisters, data)
}

// ReadInputRegistersRequest 构建读取输入寄存器请求
func ReadInputRegistersRequest(slaveID byte, address, quantity uint16) []byte {
	data := make([]byte, 4)
	binary.BigEndian.PutUint16(data[0:2], address)
	binary.BigEndian.PutUint16(data[2:4], quantity)
	return BuildRTUFrame(slaveID, FunctionCodeReadInputRegisters, data)
}

// WriteSingleRegisterRequest 构建写入单个寄存器请求
func WriteSingleRegisterRequest(slaveID byte, address, value uint16) []byte {
	data := make([]byte, 4)
	binary.BigEndian.PutUint16(data[0:2], address)
	binary.BigEndian.PutUint16(data[2:4], value)
	return BuildRTUFrame(slaveID, FunctionCodeWriteSingleRegister, data)
}

// ParseReadRegistersResponse 解析读取寄存器响应
func ParseReadRegistersResponse(frame *RTUFrame) ([]uint16, error) {
	if len(frame.Data) < 1 {
		return nil, ErrInvalidResponse
	}
	
	byteCount := frame.Data[0]
	if len(frame.Data) != int(byteCount)+1 {
		return nil, ErrInvalidResponse
	}
	
	registers := make([]uint16, byteCount/2)
	for i := 0; i < len(registers); i++ {
		registers[i] = binary.BigEndian.Uint16(frame.Data[1+i*2 : 1+(i+1)*2])
	}
	
	return registers, nil
}

// getExceptionError 根据异常码获取错误
func getExceptionError(exceptionCode byte) error {
	switch exceptionCode {
	case 0x01:
		return ErrIllegalFunction
	case 0x02:
		return ErrIllegalDataAddress
	case 0x03:
		return ErrIllegalDataValue
	case 0x04:
		return ErrSlaveDeviceFailure
	case 0x05:
		return ErrAcknowledge
	case 0x06:
		return ErrSlaveDeviceBusy
	case 0x08:
		return ErrMemoryParityError
	case 0x0A:
		return ErrGatewayPathUnavailable
	case 0x0B:
		return ErrGatewayTargetDeviceFailedToRespond
	default:
		return errors.New("unknown exception code")
	}
}
