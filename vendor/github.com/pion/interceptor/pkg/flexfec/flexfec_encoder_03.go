// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

// Package flexfec 实现了 FlexFEC（灵活前向纠错）来恢复因丢包而丢失的 RTP 数据包
// 基于 RFC 8627 规范：https://datatracker.ietf.org/doc/html/rfc8627
package flexfec

import (
	"encoding/binary"
	"sync"

	"github.com/pion/rtp"
)

const (
	// BaseFec03HeaderSize 表示 FlexFEC-03 最小 FEC 载荷头大小（包括必需的第一个掩码）
	BaseFec03HeaderSize = 20
	// maxRTPPacketSize 表示 RTP 包缓冲区的最大大小
	// 这是典型 RTP 包的合理上限
	maxRTPPacketSize = 1500
)

// bufferPool 是一个全局缓冲区池，用于复用 RTP 包缓冲区以减少内存分配
var bufferPool = sync.Pool{ //nolint:gochecknoglobals
	New: func() any {
		b := make([]byte, maxRTPPacketSize)
		return &b
	},
}

// FlexEncoder03 实现了 FlexFEC-03（草案版本）的 FEC 编码机制
// 这是与 Chrome 等浏览器兼容的版本
type FlexEncoder03 struct {
	fecBaseSn   uint16            // FEC 包的起始序列号
	payloadType uint8             // FEC 包的载荷类型
	ssrc        uint32            // FEC 包的 SSRC（同步源标识符）
	coverage    *ProtectionCoverage // 保护覆盖范围，定义哪些包被哪些 FEC 包保护
}

// FlexEncoder03Factory 是 FlexFEC-03 编码器的工厂
type FlexEncoder03Factory struct{}

// NewEncoder 创建新的 FlexFEC-03 编码器
func (f FlexEncoder03Factory) NewEncoder(payloadType uint8, ssrc uint32) FlexEncoder {
	return NewFlexEncoder03(payloadType, ssrc)
}

// NewFlexEncoder03 创建新的 FlexFEC-03 编码器实例
func NewFlexEncoder03(payloadType uint8, ssrc uint32) *FlexEncoder03 {
	return &FlexEncoder03{
		payloadType: payloadType, // FEC 包的载荷类型
		ssrc:        ssrc,        // FEC 包的 SSRC
		fecBaseSn:   uint16(1000), // FEC 包的起始序列号（任意值）
	}
}

// EncodeFec 生成 FEC 包来保护指定的媒体包
// 返回包含 FEC 载荷的 RTP 包列表
// 如果 mediaPackets 数组中有缺失的 RTP 包或包乱序传递，此方法返回 nil
func (flex *FlexEncoder03) EncodeFec(mediaPackets []rtp.Packet, numFecPackets uint32) []rtp.Packet {
	// 检查 mediaPackets 是否为空
	if len(mediaPackets) == 0 {
		return nil
	}

	// 通过比较序列号检查 RTP 包是否按顺序
	for i := 1; i < len(mediaPackets); i++ {
		if mediaPackets[i].SequenceNumber != mediaPackets[i-1].SequenceNumber+1 {
			// 包不按顺序或存在缺失的包
			return nil
		}
	}

	// 首先定义哪些 FEC 包保护哪些媒体包
	if flex.coverage == nil {
		// 首次创建覆盖范围
		flex.coverage = NewCoverage(mediaPackets, numFecPackets)
	} else {
		// 更新现有的覆盖范围
		flex.coverage.UpdateCoverage(mediaPackets, numFecPackets)
	}

	if flex.coverage == nil {
		return nil // 无法创建覆盖范围
	}

	// 生成 FEC 载荷
	fecPackets := make([]rtp.Packet, 0, numFecPackets)
	for fecPacketIndex := uint32(0); fecPacketIndex < numFecPackets; fecPacketIndex++ {
		// 为每个 FEC 包索引生成对应的 FEC 包
		fecPacket, ok := flex.encodeFlexFecPacket(fecPacketIndex, mediaPackets[0].SequenceNumber)
		if ok {
			fecPackets = append(fecPackets, fecPacket)
		}
	}

	return fecPackets
}

// encodeFlexFecPacket 编码单个 FlexFEC-03 包
// fecPacketIndex: FEC 包的索引
// mediaBaseSn: 媒体包的基础序列号
// 返回 RTP 包和成功标志
//nolint:cyclop // 函数复杂度较高，但逻辑清晰
func (flex *FlexEncoder03) encodeFlexFecPacket(fecPacketIndex uint32, mediaBaseSn uint16) (rtp.Packet, bool) {
	// 获取此 FEC 包要保护的媒体包迭代器和掩码
	mediaPackets := flex.coverage.GetCoveredBy(fecPacketIndex)
	mask1 := flex.coverage.ExtractMask1(fecPacketIndex)
	optionalMask2 := flex.coverage.ExtractMask2(fecPacketIndex)
	optionalMask3 := flex.coverage.ExtractMask3_03(fecPacketIndex)

	/*
	    FlexFEC-03 头部格式（草案版本）：
	    0                   1                   2                   3
	    0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |0|0| P|X|  CC  |M| PT recovery |         length recovery       |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |                          TS recovery                          |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |   SSRCCount   |                    reserved                   |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |                             SSRC_i                            |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |           SN base_i           |k|          Mask [0-14]        |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |k|                   Mask [15-45] (optional)                   |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |k|                                                             |
	   +-+                   Mask [46-108] (optional)                  |
	   |                                                               |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	   |                     ... next in SSRC_i ...                    |
	   +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	*/

	// 检查是否有媒体包要保护
	if !mediaPackets.HasNext() {
		return rtp.Packet{}, false
	}

	// 计算头部大小 - 这取决于位掩码的大小
	headerSize := BaseFec03HeaderSize
	if optionalMask2 > 0 || optionalMask3 > 0 {
		headerSize += 4 // 第二个掩码需要额外 4 字节
	}
	if optionalMask3 > 0 {
		headerSize += 8 // 第三个掩码需要额外 8 字节
	}

	// 找出所有媒体包中的最大载荷大小
	maxPayloadSize := 0
	for mediaPackets.HasNext() {
		maxPayloadSize = max(maxPayloadSize, mediaPackets.Next().MarshalSize()-BaseRTPHeaderSize)
	}
	mediaPackets.Reset() // 重置迭代器以便后续使用

	// 分配完整的 FEC 载荷缓冲区（头部 + 修复载荷）
	flexFecPayload := make([]byte, headerSize+maxPayloadSize)

	// 将缓冲区分为头部和修复载荷两部分
	flexFecHeader := flexFecPayload[:headerSize]
	flexFecRepairPayload := flexFecPayload[headerSize : headerSize+maxPayloadSize]

	// 从缓冲区池获取临时缓冲区，避免频繁内存分配
	bufferFromPool := bufferPool.Get().(*[]byte) //nolint:forcetypeassert
	defer bufferPool.Put(bufferFromPool) // 确保缓冲区被归还
	tmpMediaPacketBuf := *bufferFromPool // 获取实际缓冲区

	// 遍历所有媒体包，进行 XOR 操作生成 FEC 数据
	for mediaPackets.HasNext() {
		mediaPacket := mediaPackets.Next()
		packetSize := mediaPacket.MarshalSize()

		// 如果包太大，超出了固定缓冲区大小，则动态分配更大的缓冲区
		if packetSize > len(tmpMediaPacketBuf) {
			tmpMediaPacketBuf = make([]byte, packetSize)
		}

		// 将媒体包序列化到临时缓冲区
		n, err := mediaPacket.MarshalTo(tmpMediaPacketBuf[:packetSize])
		if n == 0 || err != nil {
			return rtp.Packet{}, false // 序列化失败
		}

		// XOR 头部的前 2 字节：V, P, X, CC, M, PT 字段
		flexFecHeader[0] ^= tmpMediaPacketBuf[0]
		flexFecHeader[1] ^= tmpMediaPacketBuf[1]

		// 清除前 2 位（FlexFEC 要求这两位为 0）
		flexFecHeader[0] &= 0b00111111

		// XOR 长度恢复字段
		lengthRecoveryVal := uint16(mediaPacket.MarshalSize() - BaseRTPHeaderSize) //nolint:gosec // G115
		flexFecHeader[2] ^= uint8(lengthRecoveryVal >> 8)                          //nolint:gosec // G115
		flexFecHeader[3] ^= uint8(lengthRecoveryVal)                               //nolint:gosec // G115

		// XOR 头部的第 5 到第 8 字节：时间戳字段
		flexFecHeader[4] ^= tmpMediaPacketBuf[4]
		flexFecHeader[5] ^= tmpMediaPacketBuf[5]
		flexFecHeader[6] ^= tmpMediaPacketBuf[6]
		flexFecHeader[7] ^= tmpMediaPacketBuf[7]

		// 处理 FlexFEC 修复载荷（RTP 头部后的字节）
		for byteIndex := 0; byteIndex < packetSize-BaseRTPHeaderSize; byteIndex++ {
			flexFecRepairPayload[byteIndex] ^= tmpMediaPacketBuf[byteIndex+BaseRTPHeaderSize]
		}
	}

	// 写入 SSRC 计数（FlexFEC-03 要求为 1）
	flexFecHeader[8] = 1

	// 在保留字段写入 0
	flexFecHeader[9] = 0
	flexFecHeader[10] = 0
	flexFecHeader[11] = 0

	// 写入受此 FEC 包保护的媒体包的 SSRC
	binary.BigEndian.PutUint32(flexFecHeader[12:16], mediaPackets.First().SSRC)

	// 写入媒体包批次的基础序列号
	binary.BigEndian.PutUint16(flexFecHeader[16:18], mediaBaseSn)

	// 将位掩码写入头部
	binary.BigEndian.PutUint16(flexFecHeader[18:20], mask1)

	// 根据可选掩码的存在情况设置 k 位
	if optionalMask2 == 0 && optionalMask3 == 0 {
		// 只有第一个掩码，设置其 k 位
		flexFecHeader[18] |= 0b10000000
	} else {
		// 有第二个掩码
		binary.BigEndian.PutUint32(flexFecHeader[20:24], optionalMask2)

		if optionalMask3 == 0 {
			// 只有第二个掩码，设置其 k 位
			flexFecHeader[20] |= 0b10000000
		} else {
			// 有第三个掩码
			binary.BigEndian.PutUint64(flexFecHeader[24:32], optionalMask3)
			flexFecHeader[24] |= 0b10000000 // 设置第三个掩码的 k 位
		}
	}

	// 构建完整的 RTP 包
	packet := rtp.Packet{
		Header: rtp.Header{
			Version:        2,                 // RTP 版本号
			Padding:        false,             // 无填充
			Extension:      false,             // 无扩展头
			Marker:         false,             // 标记位设为 false
			PayloadType:    flex.payloadType,  // FEC 包的载荷类型
			SequenceNumber: flex.fecBaseSn,    // 使用当前的 FEC 序列号
			Timestamp:      54243243,          // 时间戳（固定值，实际应用中应使用合适的值）
			SSRC:           flex.ssrc,         // FEC 包的 SSRC
			CSRC:           []uint32{},        // 空 CSRC 列表
		},
		Payload: flexFecPayload, // 包含头部和修复载荷的完整数据
	}
	flex.fecBaseSn++ // 为下一个 FEC 包增加序列号

	return packet, true
}
