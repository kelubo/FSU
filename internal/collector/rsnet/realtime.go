package rsnet

import (
	"encoding/binary"
	"math"
	"strconv"
)

// RealtimeData 表示一帧实时数据（mark EA03）。
type RealtimeData struct {
	DeviceID       int
	Address        [4]byte
	Nodes          []NodeData
	Longitude      float64
	Latitude       float64
	CoordinateType int
	RelayStatus    string
}

// decodeRealtime 解析实时数据帧。
// 帧布局（相对帧尾）：[-6..-3]=地址 4B、[-2]=校验和、[-1]=结束符；
// 另有 [-12]=var8、[-11]=var7、[-10..-7]=经度(小端)、[-6..-3]=纬度(小端)、
// [-2] 按 L 计算即坐标类型，其中 L=data[9]+4。
func decodeRealtime(data []byte) (*RealtimeData, bool) {
	if len(data) < headerLen {
		return nil, false
	}
	rt := &RealtimeData{}
	copy(rt.Address[:], data[len(data)-6:len(data)-2])
	id, ok := decodeDeviceID(rt.Address[:])
	if !ok {
		return nil, false
	}
	rt.DeviceID = id

	l := int(data[9]) + 4 // L = data[9]+4
	if l-2 >= len(data) || l-12 < 0 {
		return nil, false
	}
	var lngBuf, latBuf [4]byte
	for i := 0; i < 4; i++ {
		lngBuf[i] = byte(int(data[l-10+i]) - addrBase)
		latBuf[i] = byte(int(data[l-6+i]) - addrBase)
	}
	rt.CoordinateType = int(byte(int(data[l-2]) - addrBase))

	lngBits := binary.LittleEndian.Uint32(lngBuf[:])
	latBits := binary.LittleEndian.Uint32(latBuf[:])
	if rt.CoordinateType == 1 || rt.CoordinateType == 2 {
		rt.Latitude = float64(int32(latBits))
		rt.Longitude = float64(int32(lngBits))
	} else {
		rt.Latitude = float64(math.Float32frombits(latBits))
		rt.Longitude = float64(math.Float32frombits(lngBits))
	}

	v7 := int(data[l-11]) - addrBase
	v8 := int(data[l-12]) - addrBase
	rt.RelayStatus = relayStatus(v8, v7)

	rt.Nodes = splitNodes(data)
	return rt, true
}

// splitNodes 从实时帧中切分各节点（每节点 5 字节，起始于第 12 字节）。
// 节点数 N=(data[9]-22)/5，仅当 data[9]>22 时存在。
func splitNodes(data []byte) []NodeData {
	if len(data) < headerLen {
		return nil
	}
	n := 0
	if int(data[9]) > 22 {
		n = (int(data[9]) - 22) / 5
	}
	nodes := make([]NodeData, 0, n)
	for i := 0; i < n; i++ {
		start := headerLen + i*5
		if start+5 > len(data) {
			break
		}
		buf := make([]byte, 5)
		copy(buf, data[start:start+5])
		for j := range buf {
			buf[j] = byte(int(buf[j]) - addrBase)
		}
		nodes = append(nodes, decodeNode(buf))
	}
	return nodes
}

// bits8 返回字节低 8 位二进制字符串（等价 Java toBinaryString((v&255)+256).substring(1)）。
func bits8(v byte) string {
	return strconv.FormatUint(uint64(v)+256, 2)[1:]
}

// relayStatus 还原继电器状态字符串（对应 RealTimeData.getRelayStatus(a,b)）。
func relayStatus(a, b int) string {
	ca := []byte(bits8(byte(a)))
	cb := []byte(bits8(byte(b)))
	reverseBytes(cb)
	out := []byte{ca[1], ca[0], ca[7], ca[6], ca[5], ca[4], ca[3], ca[2]}
	return string(out) + string(cb)
}
