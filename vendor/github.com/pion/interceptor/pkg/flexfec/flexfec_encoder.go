// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

// Package flexfec 实现了 FlexFEC（灵活前向纠错）来恢复因丢包而丢失的 RTP 数据包
// 基于 RFC 8627 规范：https://datatracker.ietf.org/doc/html/rfc8627
package flexfec

import (
	"encoding/binary"

	"github.com/pion/interceptor/pkg/flexfec/util"
	"github.com/pion/rtp"
)

const (
	// BaseRTPHeaderSize 表示最小的 RTP 包头大小（字节数）
	BaseRTPHeaderSize = 12
	// BaseFecHeaderSize 表示最小的 FEC 载荷头大小（包括必需的第一个掩码）
	BaseFecHeaderSize = 12
)

// EncoderFactory 是通用 FEC 编码器的接口
// 提供创建特定 FEC 编码器实例的方法
type EncoderFactory interface {
	NewEncoder(payloadType uint8, ssrc uint32) FlexEncoder
}

// FlexEncoder 是 FecInterceptor 用于编码 FEC 包的接口
// 定义了 FEC 编码器必须实现的方法
type FlexEncoder interface {
	EncodeFec(mediaPackets []rtp.Packet, numFecPackets uint32) []rtp.Packet
}

// FlexEncoder20 是 FlexFEC-20 版本的编码器实现
// 注意：此实现仍在开发中（WIP），包含错误且没有测试
// 建议使用 FlexEncoder03 替代
type FlexEncoder20 struct {
	fecBaseSn   uint16            // FEC 包的起始序列号
	payloadType uint8             // FEC 包的载荷类型
	ssrc        uint32            // FEC 包的 SSRC（同步源标识符）
	coverage    *ProtectionCoverage // 保护覆盖范围，定义哪些包被哪些 FEC 包保护
}

// NewFlexEncoder 创建一个新的 FlexEncoder20 实例
// 注意：FlexEncoder20 实现仍在开发中，包含错误且没有测试
// 建议使用 FlexEncoder03 替代
func NewFlexEncoder(payloadType uint8, ssrc uint32) *FlexEncoder20 {
	return &FlexEncoder20{
		payloadType: payloadType, // FEC 包的载荷类型
		ssrc:        ssrc,        // FEC 包的 SSRC
		fecBaseSn:   uint16(1000), // FEC 包的起始序列号（任意值）
	}
}

// EncodeFec 生成 FEC 包来保护指定的媒体包
// 返回包含 FEC 载荷的 RTP 包列表
// 注意：此方法不考虑 mediaPackets 数组中缺失的 RTP 包，也不考虑乱序传递的情况
func (flex *FlexEncoder20) EncodeFec(mediaPackets []rtp.Packet, numFecPackets uint32) []rtp.Packet {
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
	fecPackets := make([]rtp.Packet, numFecPackets)
	for fecPacketIndex := uint32(0); fecPacketIndex < numFecPackets; fecPacketIndex++ {
		// 为每个 FEC 包索引生成对应的 FEC 包
		fecPackets[fecPacketIndex] = flex.encodeFlexFecPacket(fecPacketIndex, mediaPackets[0].SequenceNumber)
	}

	return fecPackets
}

// encodeFlexFecPacket 编码单个 FlexFEC 包
// fecPacketIndex: FEC 包的索引
// mediaBaseSn: 媒体包的基础序列号
func (flex *FlexEncoder20) encodeFlexFecPacket(fecPacketIndex uint32, mediaBaseSn uint16) rtp.Packet {
	// 获取此 FEC 包要保护的媒体包迭代器
	mediaPacketsIt := flex.coverage.GetCoveredBy(fecPacketIndex)

	// 编码 FlexFEC 头部
	flexFecHeader := flex.encodeFlexFecHeader(
		mediaPacketsIt,                                        // 受保护的媒体包
		flex.coverage.ExtractMask1(fecPacketIndex),           // 第一个掩码（必需）
		flex.coverage.ExtractMask2(fecPacketIndex),           // 第二个掩码（可选）
		flex.coverage.ExtractMask3(fecPacketIndex),           // 第三个掩码（可选）
		mediaBaseSn,                                          // 媒体包基础序列号
	)

	// 编码 FlexFEC 修复载荷（XOR 操作的结果）
	flexFecRepairPayload := flex.encodeFlexFecRepairPayload(mediaPacketsIt.Reset())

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
		Payload: append(flexFecHeader, flexFecRepairPayload...), // 合并头部和载荷
	}
	flex.fecBaseSn++ // 为下一个 FEC 包增加序列号

	return packet
}

// encodeFlexFecHeader 编码 FlexFEC 头部
// 通过 XOR 操作将所有受保护媒体包的头部信息合并到 FEC 头部
func (flex *FlexEncoder20) encodeFlexFecHeader(
	mediaPackets *util.MediaPacketIterator, // 受保护的媒体包迭代器
	mask1 uint16,                           // 第一个掩码（15位，必需）
	optionalMask2 uint32,                   // 第二个掩码（31位，可选）
	optionalMask3 uint64,                   // 第三个掩码（63位，可选）
	mediaBaseSn uint16,                     // 媒体包基础序列号
) []byte {
	/*
	   FlexFEC 头部格式（RFC 8627）：
	   0                   1                   2                   3
	        0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |0|0|P|X|  CC   |M| PT recovery |        length recovery        |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |                          TS recovery                          |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |           SN base_i           |k|          Mask [0-14]        |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |k|                   Mask [15-45] (optional)                   |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |                     Mask [46-109] (optional)                  |
	       |                                                               |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       |   ... next SN base and Mask for CSRC_i in CSRC list ...       |
	       +-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+-+
	       :               Repair "Payload" follows FEC Header             :
	       :                                                               :
	*/

	// 计算头部大小 - 这取决于位掩码的大小
	headerSize := BaseFecHeaderSize
	if optionalMask2 > 0 {
		headerSize += 4 // 第二个掩码需要额外 4 字节
	}
	if optionalMask3 > 0 {
		headerSize += 8 // 第三个掩码需要额外 8 字节
	}

	// 分配 FlexFEC 头部缓冲区
	flexFecHeader := make([]byte, headerSize)

	// 对头部的相关字段进行 XOR 操作
	// TODO - 检查 MarshalTo() 调用是否与当前实现兼容
	tmpMediaPacketBuf := make([]byte, headerSize)
	for mediaPackets.HasNext() {
		mediaPacket := mediaPackets.Next()
		n, err := mediaPacket.MarshalTo(tmpMediaPacketBuf)

		if n == 0 || err != nil {
			return nil // 序列化失败
		}

		// XOR 头部的前 2 字节：V, P, X, CC, M, PT 字段
		flexFecHeader[0] ^= tmpMediaPacketBuf[0]
		flexFecHeader[1] ^= tmpMediaPacketBuf[1]

		// XOR 长度恢复字段
		lengthRecoveryVal := uint16(mediaPacket.MarshalSize() - BaseRTPHeaderSize) //nolint:gosec // G115
		flexFecHeader[2] ^= uint8(lengthRecoveryVal >> 8)                          //nolint:gosec // G115
		flexFecHeader[3] ^= uint8(lengthRecoveryVal)                               //nolint:gosec // G115

		// XOR 头部的第 5 到第 8 字节：时间戳字段
		// 注意：这里有 bug，应该是 XOR tmpMediaPacketBuf 而不是 flexFecHeader
		flexFecHeader[4] ^= flexFecHeader[4]
		flexFecHeader[5] ^= flexFecHeader[5]
		flexFecHeader[6] ^= flexFecHeader[6]
		flexFecHeader[7] ^= flexFecHeader[7]
	}

	// 写入媒体包批次的基础序列号
	binary.BigEndian.PutUint16(flexFecHeader[8:10], mediaBaseSn)

	// 将位掩码写入头部
	binary.BigEndian.PutUint16(flexFecHeader[10:12], mask1)

	if optionalMask2 > 0 {
		binary.BigEndian.PutUint32(flexFecHeader[12:16], optionalMask2)
		flexFecHeader[10] |= 0b10000000 // 设置 k 位，表示有第二个掩码
	}
	if optionalMask3 > 0 {
		binary.BigEndian.PutUint64(flexFecHeader[16:24], optionalMask3)
		flexFecHeader[12] |= 0b10000000 // 设置 k 位，表示有第三个掩码
	}

	return flexFecHeader
}

// encodeFlexFecRepairPayload 编码 FlexFEC 修复载荷
// 通过对所有受保护媒体包的载荷进行 XOR 操作来生成修复数据
func (flex *FlexEncoder20) encodeFlexFecRepairPayload(mediaPackets *util.MediaPacketIterator) []byte {
	// 初始化 FEC 载荷，使用第一个媒体包载荷的长度
	flexFecPayload := make([]byte, len(mediaPackets.First().Payload))

	// 对每个媒体包的载荷进行 XOR 操作
	for mediaPackets.HasNext() {
		mediaPacketPayload := mediaPackets.Next().Payload

		// 如果当前 FEC 载荷缓冲区太小，需要扩容
		if len(flexFecPayload) < len(mediaPacketPayload) {
			// 预期的 FEC 包载荷比当前能存储的更大，需要调整大小
			flexFecPayloadTmp := make([]byte, len(mediaPacketPayload))
			copy(flexFecPayloadTmp, flexFecPayload) // 复制现有数据
			flexFecPayload = flexFecPayloadTmp
		}

		// 对载荷的每个字节进行 XOR 操作
		for byteIndex := 0; byteIndex < len(mediaPacketPayload); byteIndex++ {
			flexFecPayload[byteIndex] ^= mediaPacketPayload[byteIndex]
		}
	}

	return flexFecPayload
}
