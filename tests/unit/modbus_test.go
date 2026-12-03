package unit

import (
	"testing"

	"fsu/internal/collector/modbus"
)

// TestCRC 测试CRC校验
func TestCRC(t *testing.T) {
	// 测试案例1: 01 03 00 00 00 02 -> CRC = 0x0BC4（报文顺序 C4 0B）
	data1 := []byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02}
	expectedCRC1 := uint16(0x0BC4)
	calculatedCRC1 := modbus.CalculateCRC(data1)
	if calculatedCRC1 != expectedCRC1 {
		t.Errorf("CRC calculation failed for data1: expected 0x%04X, got 0x%04X", expectedCRC1, calculatedCRC1)
	}

	// 测试案例2: 02 04 00 01 00 01 -> CRC = 0x3960（报文顺序 60 39）
	data2 := []byte{0x02, 0x04, 0x00, 0x01, 0x00, 0x01}
	expectedCRC2 := uint16(0x3960)
	calculatedCRC2 := modbus.CalculateCRC(data2)
	if calculatedCRC2 != expectedCRC2 {
		t.Errorf("CRC calculation failed for data2: expected 0x%04X, got 0x%04X", expectedCRC2, calculatedCRC2)
	}

	// 测试案例3: 空数据
	data3 := []byte{}
	expectedCRC3 := uint16(0xFFFF)
	calculatedCRC3 := modbus.CalculateCRC(data3)
	if calculatedCRC3 != expectedCRC3 {
		t.Errorf("CRC calculation failed for data3: expected 0x%04X, got 0x%04X", expectedCRC3, calculatedCRC3)
	}
}

// TestCheckCRC 测试CRC检查
func TestCheckCRC(t *testing.T) {
	// 测试有效CRC：CRC 低字节在前（C4 0B）
	validFrame := []byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02, 0xC4, 0x0B}
	if !modbus.CheckCRC(validFrame) {
		t.Error("CheckCRC failed for valid frame")
	}

	// 测试无效CRC
	invalidFrame := []byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00}
	if modbus.CheckCRC(invalidFrame) {
		t.Error("CheckCRC passed for invalid frame")
	}

	// 测试长度不足的帧
	if modbus.CheckCRC([]byte{0x01, 0x03}) {
		t.Error("CheckCRC passed for too short frame")
	}
}

// TestBuildRTUFrame 测试构建RTU帧
func TestBuildRTUFrame(t *testing.T) {
	// 测试构建读取保持寄存器请求
	slaveID := byte(0x01)
	functionCode := byte(0x03)
	data := []byte{0x00, 0x00, 0x00, 0x02}

	frame := modbus.BuildRTUFrame(slaveID, functionCode, data)

	// 验证帧长度
	if len(frame) != 6+2 { // 6字节数据 + 2字节CRC
		t.Errorf("Frame length incorrect: expected 8, got %d", len(frame))
	}

	// 验证帧内容，CRC 低字节在前
	expectedFrame := []byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02, 0xC4, 0x0B}
	for i, b := range expectedFrame {
		if frame[i] != b {
			t.Errorf("Frame byte %d incorrect: expected 0x%02X, got 0x%02X", i, b, frame[i])
		}
	}
}

// TestParseRTUFrame 测试解析RTU帧
func TestParseRTUFrame(t *testing.T) {
	// 测试解析正常响应，CRC 低字节在前（DB DA 对应 0xDADB）
	response := []byte{0x01, 0x03, 0x04, 0x00, 0x0A, 0x00, 0x64, 0xDB, 0xDA}
	frame, err := modbus.ParseRTUFrame(response)
	if err != nil {
		t.Fatalf("ParseRTUFrame failed: %v", err)
	}

	if frame.SlaveID != 0x01 {
		t.Errorf("SlaveID incorrect: expected 0x01, got 0x%02X", frame.SlaveID)
	}

	if frame.FunctionCode != 0x03 {
		t.Errorf("FunctionCode incorrect: expected 0x03, got 0x%02X", frame.FunctionCode)
	}

	// Data 包含 1 字节字节数 + 4 字节寄存器数据
	if len(frame.Data) != 5 {
		t.Errorf("Data length incorrect: expected 5, got %d", len(frame.Data))
	}

	// 测试 CRC 错误的响应
	badCRC := []byte{0x01, 0x03, 0x04, 0x00, 0x0A, 0x00, 0x64, 0x00, 0x00}
	if _, err = modbus.ParseRTUFrame(badCRC); err == nil {
		t.Error("ParseRTUFrame should have failed for bad CRC")
	}

	// 测试解析异常响应
	exceptionResponse := []byte{0x01, 0x83, 0x02, 0x00, 0x00}
	_, err = modbus.ParseRTUFrame(exceptionResponse)
	if err == nil {
		t.Error("ParseRTUFrame should have failed for exception response")
	}

	// 测试解析无效响应
	invalidResponse := []byte{0x01, 0x03}
	_, err = modbus.ParseRTUFrame(invalidResponse)
	if err == nil {
		t.Error("ParseRTUFrame should have failed for invalid response")
	}
}

// TestParseReadRegistersResponse 测试解析读取寄存器响应
func TestParseReadRegistersResponse(t *testing.T) {
	// 测试解析正常响应
	frame := &modbus.RTUFrame{
		SlaveID:     0x01,
		FunctionCode: 0x03,
		Data:        []byte{0x04, 0x00, 0x0A, 0x00, 0x64},
		CRC:         0x31CA,
	}

	registers, err := modbus.ParseReadRegistersResponse(frame)
	if err != nil {
		t.Errorf("ParseReadRegistersResponse failed: %v", err)
	}

	if len(registers) != 2 {
		t.Errorf("Registers length incorrect: expected 2, got %d", len(registers))
	}

	if registers[0] != 0x000A {
		t.Errorf("First register incorrect: expected 0x000A, got 0x%04X", registers[0])
	}

	if registers[1] != 0x0064 {
		t.Errorf("Second register incorrect: expected 0x0064, got 0x%04X", registers[1])
	}

	// 测试解析无效响应
	invalidFrame := &modbus.RTUFrame{
		SlaveID:     0x01,
		FunctionCode: 0x03,
		Data:        []byte{},
		CRC:         0x0000,
	}

	_, err = modbus.ParseReadRegistersResponse(invalidFrame)
	if err == nil {
		t.Error("ParseReadRegistersResponse should have failed for invalid frame")
	}
}
