package rsnet

// NodeData 表示实时数据帧中的单个温湿度节点。
type NodeData struct {
	NodeID      int
	Temperature float64 // 单位 ℃
	Humidity    float64 // 单位 %RH
}

// decodeNode 解析单个节点的 5 字节数据（已做过 -51 偏移还原）。
// 布局：[0]=节点号, [1]=温度低字节, [2]=温度高字节, [3]=湿度低字节, [4]=湿度高字节。
// 温度采用符号-幅值编码：高字节 bit7 为符号位，其余 15 位为幅值，单位 0.1℃；
// 湿度为无符号 16 位，单位 0.1%RH。
func decodeNode(b []byte) NodeData {
	var n NodeData
	if len(b) > 1 {
		n.NodeID = int(b[0])
	}
	if len(b) >= 3 {
		magnitude := uint16(b[2]&0x7F)<<8 | uint16(b[1])
		temp := float64(magnitude) / 10.0
		if b[2]&0x80 != 0 {
			temp = -temp
		}
		n.Temperature = temp
	}
	if len(b) >= 5 {
		hum := uint16(b[4])<<8 | uint16(b[3])
		n.Humidity = float64(hum) / 10.0
	}
	return n
}
