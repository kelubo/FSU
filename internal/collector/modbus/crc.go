package modbus

import "encoding/binary"

// CalculateCRC 计算 Modbus RTU 使用的 CRC-16（多项式 0xA001，初值 0xFFFF）。
// 返回值为 16 位 CRC 寄存器值；按 Modbus 规范，报文中低字节在前、高字节在后。
func CalculateCRC(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&0x0001 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// CheckCRC 校验帧末尾两字节的 CRC 是否正确。
// 帧中 CRC 按 Modbus 规范低字节在前、高字节在后排列。
func CheckCRC(frame []byte) bool {
	if len(frame) < 4 {
		return false
	}
	expected := binary.LittleEndian.Uint16(frame[len(frame)-2:])
	return CalculateCRC(frame[:len(frame)-2]) == expected
}
