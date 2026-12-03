package rsnet

// ackableMark 返回该 mark 是否需要设备下行应答。
func ackableMark(m uint16) bool {
	switch m {
	case markLogin, markHeartbeat, markRealtime, markStoreEA09, markStoreEA0A, markStoreEC09:
		return true
	}
	return false
}

// knownMark 判断是否为 SDK 已定义的帧标记（未知 mark 会导致连接关闭）。
func knownMark(m uint16) bool {
	switch m {
	case markParamIds, markParam, markWriteParamAck, markTransDataAck,
		markLogin, markHeartbeat, markRealtime, markStoreEA09, markStoreEA0A,
		markTimmingAck, markQW, markTelecontrolAck, markStoreEC09:
		return true
	}
	return false
}

// ackMarkBytes 返回应答帧的 [10]、[11] 字节。
// SDK 的 Command.getAck 按数据类型硬编码，并非回显入帧的 mark 字节：
// 登录→{51,29}、心跳→{53,29}、实时→{54,29}、存储(EA09/EA0A/EC09)→{60,29}。
func ackMarkBytes(m uint16) ([2]byte, bool) {
	switch m {
	case markLogin:
		return [2]byte{51, 29}, true
	case markHeartbeat:
		return [2]byte{53, 29}, true
	case markRealtime:
		return [2]byte{54, 29}, true
	case markStoreEA09, markStoreEA0A, markStoreEC09:
		return [2]byte{60, 29}, true
	}
	return [2]byte{}, false
}

// buildAck 依据入帧构造标准 18 字节应答帧。
// 模板：[0]=0x68、[1..6]=0x88、[7]=0x68、[8]=0x20、[9]=6、
// [10]/[11]=类型字节、[12..15]=设备地址、[16]=累加和、[17]=0x16。
func buildAck(frame []byte) ([]byte, bool) {
	if len(frame) < headerLen {
		return nil, false
	}
	mb, ok := ackMarkBytes(decodeMark(frame))
	if !ok {
		return nil, false
	}
	ack := make([]byte, ackLen)
	ack[0] = frameHead
	for i := 1; i <= 6; i++ {
		ack[i] = 0x88
	}
	ack[7] = frameHead
	ack[8] = frameFlag
	ack[9] = 6
	ack[10] = mb[0]
	ack[11] = mb[1]
	copy(ack[12:16], frame[len(frame)-6:len(frame)-2])
	ack[16] = checksum(ack, 16)
	ack[17] = frameTail
	return ack, true
}
