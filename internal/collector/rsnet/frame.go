package rsnet

import (
	"strconv"
	"strings"
)

// 仁硕电子（建大仁科）网络设备私有协议（RS-3.0）帧解析。
// 本实现依据 RSNetDevice-2.2.2.jar 的字节码反汇编逐字节还原。

const (
	// headerLen 通用帧头长度：
	// [0]=0x68,[1..6]=0x88,[7]=0x68,[8]=0x20,[9]=长度,[10]/[11]=mark 编码
	headerLen = 12
	// ackLen 下行应答帧长度
	ackLen = 18
	// maxFrameLen 单帧最大长度，用于防止缓冲区被异常数据撑满
	maxFrameLen = 4096
	// addrBase 协议内所有地址类字节的偏移量（发送端 +51，接收端 -51）
	addrBase = 51

	frameHead = 0x68 // 帧起始字节
	frameTail = 0x16 // 帧结束字节
	frameFlag = 0x20 // 帧头标志字节
)

// 帧标记（由 data[11]-51 作为高字节、data[10]-51 作为低字节组合而成）
const (
	markParamIds       = 0x8000
	markParam          = 0x8001
	markWriteParamAck  = 0x8002
	markTransDataAck   = 0x8003
	markLogin          = 0xEA00
	markHeartbeat      = 0xEA02
	markRealtime       = 0xEA03
	markStoreEA09      = 0xEA09
	markStoreEA0A      = 0xEA0A
	markTimmingAck     = 0xEA0B
	markQW             = 0xEA0C
	markTelecontrolAck = 0xEB01
	markStoreEC09      = 0xEC09
)

// frameLength 返回整帧长度：data[9]+12。
func frameLength(data []byte) int {
	if len(data) < headerLen {
		return 0
	}
	return int(data[9]) + headerLen
}

// decodeMark 解码帧标记：hi=data[11]-51，lo=data[10]-51，返回 (hi<<8)|lo。
func decodeMark(data []byte) uint16 {
	if len(data) < headerLen {
		return 0
	}
	hi := byte(int(data[11]) - addrBase)
	lo := byte(int(data[10]) - addrBase)
	return uint16(hi)<<8 | uint16(lo)
}

// hexString 逐字节转为两位十六进制字符串（对应 Utils.getHexString）。
func hexString(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	const digits = "0123456789abcdef"
	var sb strings.Builder
	for _, v := range b {
		sb.WriteByte(digits[v>>4])
		sb.WriteByte(digits[v&0x0F])
	}
	return sb.String()
}

// reverseBytes 原地反转字节切片（对应 Utils.reverseBytes）。
func reverseBytes(b []byte) {
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
}

// decodeDeviceID 还原设备编号（对应 Utils.getIntAddress）：
// 各字节减 51 → 反转 → 十六进制字符串 → 按十进制解析。
func decodeDeviceID(a []byte) (int, bool) {
	if len(a) == 0 {
		return 0, false
	}
	buf := make([]byte, len(a))
	for i, v := range a {
		buf[i] = byte(int(v) - addrBase)
	}
	reverseBytes(buf)
	id, err := strconv.Atoi(hexString(buf))
	if err != nil {
		return 0, false
	}
	return id, true
}

// checksum 计算前 n 个字节的单字节累加和（对应 Utils.CheckSum）。
func checksum(data []byte, n int) byte {
	var sum byte
	for i := 0; i < n && i < len(data); i++ {
		sum += data[i]
	}
	return sum
}

// verifyFrame 校验帧尾与校验和。
func verifyFrame(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	return data[len(data)-1] == frameTail && checksum(data, len(data)-2) == data[len(data)-2]
}
