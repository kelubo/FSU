package rsnet

import (
	"encoding/binary"
	"math"
	"strconv"
	"testing"
)

// encodeAddress 是 Utils.getBytesAddress(int) 的等价实现：
// 十进制字符串 → BCD 字节 → 各字节 +51 → 反转。
func encodeAddress(id int) []byte {
	s := strconv.Itoa(id)
	if len(s)%2 != 0 {
		s = "0" + s
	}
	b := make([]byte, len(s)/2)
	for i := range b {
		hi := s[2*i] - '0'
		lo := s[2*i+1] - '0'
		b[i] = hi<<4 | lo
	}
	for i := range b {
		b[i] += addrBase
	}
	reverseBytes(b)
	return b
}

// buildRealtimeFrame 程序化构造一帧实时数据（mark EA03），供测试使用。
// 帧长 total=data[9]+12，节点数 N=(data[9]-22)/5，节点区自第 12 字节起每节点 5 字节。
func buildRealtimeFrame(deviceID int, nodes []NodeData, lng, lat float32, coordType byte) []byte {
	n := len(nodes)
	l := 22 + 5*n
	total := l + 12
	f := make([]byte, total)
	f[0] = frameHead
	for i := 1; i <= 6; i++ {
		f[i] = 0x88
	}
	f[7] = frameHead
	f[8] = frameFlag
	f[9] = byte(l)
	// mark EA03：data[10]=lo+51, data[11]=hi+51
	// 先转成 byte 再偏移，超出 0xFF 的部分按协议自然回绕。
	mark := uint16(0xEA03)
	f[10] = byte(mark) + addrBase
	f[11] = byte(mark>>8) + addrBase

	for i, nd := range nodes {
		start := headerLen + i*5
		mag := uint16(math.Round(math.Abs(nd.Temperature) * 10))
		if nd.Temperature < 0 {
			mag |= 0x8000
		}
		hum := uint16(math.Round(nd.Humidity * 10))
		raw := []byte{byte(nd.NodeID), byte(mag & 0xFF), byte(mag >> 8), byte(hum & 0xFF), byte(hum >> 8)}
		for j, b := range raw {
			f[start+j] = b + addrBase
		}
	}

	lv := l + 4
	f[lv-12] = 0 + addrBase        // var8
	f[lv-11] = 0 + addrBase        // var7
	var lngB, latB [4]byte
	binary.LittleEndian.PutUint32(lngB[:], math.Float32bits(lng))
	binary.LittleEndian.PutUint32(latB[:], math.Float32bits(lat))
	for i := 0; i < 4; i++ {
		f[lv-10+i] = lngB[i] + addrBase
		f[lv-6+i] = latB[i] + addrBase
	}
	f[lv-2] = coordType + addrBase

	copy(f[total-6:total-2], encodeAddress(deviceID))
	f[total-2] = checksum(f, total-2)
	f[total-1] = frameTail
	return f
}

func TestDecodeNode(t *testing.T) {
	// 正值：25.3℃ / 60.5%RH
	pos := decodeNode([]byte{1, 253, 0x00, 93, 2})
	if pos.NodeID != 1 {
		t.Fatalf("NodeID = %d, want 1", pos.NodeID)
	}
	if math.Abs(pos.Temperature-25.3) > 0.001 {
		t.Errorf("Temperature = %v, want 25.3", pos.Temperature)
	}
	if math.Abs(pos.Humidity-60.5) > 0.001 {
		t.Errorf("Humidity = %v, want 60.5", pos.Humidity)
	}

	// 负值：-10.5℃（符号-幅值编码，bit15 为符号位）
	neg := decodeNode([]byte{2, 105, 0x80, 50, 1})
	if neg.NodeID != 2 {
		t.Fatalf("NodeID = %d, want 2", neg.NodeID)
	}
	if math.Abs(neg.Temperature-(-10.5)) > 0.001 {
		t.Errorf("Temperature = %v, want -10.5", neg.Temperature)
	}
	if math.Abs(neg.Humidity-30.6) > 0.001 {
		t.Errorf("Humidity = %v, want 30.6", neg.Humidity)
	}
}

func TestRelayStatus(t *testing.T) {
	if got := relayStatus(1, 1); got != "0010000010000000" {
		t.Errorf("relayStatus(1,1) = %q, want %q", got, "0010000010000000")
	}
}

func TestDecodeDeviceID(t *testing.T) {
	const id = 12345678
	addr := encodeAddress(id)
	got, ok := decodeDeviceID(addr)
	if !ok || got != id {
		t.Fatalf("decodeDeviceID(%v) = (%d, %v), want (%d, true)", addr, got, ok, id)
	}
}

func TestDecodeRealtime(t *testing.T) {
	const id = 87654321
	nodes := []NodeData{
		{NodeID: 1, Temperature: 25.3, Humidity: 60.5},
		{NodeID: 2, Temperature: -5.2, Humidity: 41.0},
	}
	frame := buildRealtimeFrame(id, nodes, 116.397, 39.908, 0)

	if got := frameLength(frame); got != len(frame) {
		t.Fatalf("frameLength = %d, want %d", got, len(frame))
	}
	if got := decodeMark(frame); got != markRealtime {
		t.Fatalf("decodeMark = %04X, want %04X", got, markRealtime)
	}
	if !verifyFrame(frame) {
		t.Fatal("verifyFrame = false, want true")
	}

	rt, ok := decodeRealtime(frame)
	if !ok {
		t.Fatal("decodeRealtime returned !ok")
	}
	if rt.DeviceID != id {
		t.Errorf("DeviceID = %d, want %d", rt.DeviceID, id)
	}
	if len(rt.Nodes) != 2 {
		t.Fatalf("len(Nodes) = %d, want 2", len(rt.Nodes))
	}
	if math.Abs(rt.Nodes[0].Temperature-25.3) > 0.001 || math.Abs(rt.Nodes[0].Humidity-60.5) > 0.001 {
		t.Errorf("node0 = %+v, want {25.3 60.5}", rt.Nodes[0])
	}
	if math.Abs(rt.Nodes[1].Temperature-(-5.2)) > 0.001 || math.Abs(rt.Nodes[1].Humidity-41.0) > 0.001 {
		t.Errorf("node1 = %+v, want {-5.2 41.0}", rt.Nodes[1])
	}
	if math.Abs(rt.Longitude-116.397) > 0.01 {
		t.Errorf("Longitude = %v, want ~116.397", rt.Longitude)
	}
	if math.Abs(rt.Latitude-39.908) > 0.01 {
		t.Errorf("Latitude = %v, want ~39.908", rt.Latitude)
	}
	if rt.CoordinateType != 0 {
		t.Errorf("CoordinateType = %d, want 0", rt.CoordinateType)
	}
}

func TestBuildAck(t *testing.T) {
	const id = 12345678
	frame := buildRealtimeFrame(id, []NodeData{{NodeID: 1, Temperature: 20.0, Humidity: 50.0}}, 0, 0, 0)

	ack, ok := buildAck(frame)
	if !ok {
		t.Fatal("buildAck returned !ok")
	}
	if len(ack) != ackLen {
		t.Fatalf("len(ack) = %d, want %d", len(ack), ackLen)
	}
	if ack[0] != frameHead || ack[7] != frameHead || ack[8] != frameFlag {
		t.Errorf("ack 头部不符: % X", ack[:9])
	}
	for i := 1; i <= 6; i++ {
		if ack[i] != 0x88 {
			t.Fatalf("ack[%d] = %02X, want 88", i, ack[i])
		}
	}
	if ack[9] != 6 {
		t.Errorf("ack[9] = %d, want 6", ack[9])
	}
	// 实时帧 → 类型字节 {54,29}
	if ack[10] != 54 || ack[11] != 29 {
		t.Errorf("ack 类型字节 = [%d %d], want [54 29]", ack[10], ack[11])
	}
	// 地址回填
	wantAddr := encodeAddress(id)
	for i := 0; i < 4; i++ {
		if ack[12+i] != wantAddr[i] {
			t.Errorf("ack 地址[%d] = %02X, want %02X", i, ack[12+i], wantAddr[i])
		}
	}
	if ack[16] != checksum(ack, 16) {
		t.Errorf("ack 校验和 = %02X, want %02X", ack[16], checksum(ack, 16))
	}
	if ack[17] != frameTail {
		t.Errorf("ack 结束符 = %02X, want %02X", ack[17], frameTail)
	}
}

func TestMarkClassification(t *testing.T) {
	for _, m := range []uint16{markLogin, markHeartbeat, markRealtime, markStoreEA09, markStoreEA0A, markStoreEC09} {
		if !ackableMark(m) {
			t.Errorf("ackableMark(%04X) = false, want true", m)
		}
		if !knownMark(m) {
			t.Errorf("knownMark(%04X) = false, want true", m)
		}
	}
	if ackableMark(0xFFFF) {
		t.Error("ackableMark(0xFFFF) = true, want false")
	}
	if knownMark(0xFFFF) {
		t.Error("knownMark(0xFFFF) = true, want false")
	}
}
