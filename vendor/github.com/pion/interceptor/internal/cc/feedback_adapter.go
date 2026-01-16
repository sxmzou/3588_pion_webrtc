// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package cc

import (
	"container/list"
	"errors"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/internal/ntp"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

// TwccExtensionAttributesKey 在属性集合中标识TWCC值，避免重新解析
const TwccExtensionAttributesKey = iota

var (
	errMissingTWCCExtension = errors.New("missing transport layer cc header extension") // 缺少传输层拥塞控制头扩展
	errInvalidFeedback      = errors.New("invalid feedback")                            // 无效的反馈
)

// FeedbackAdapter 将传入的RTCP包（TWCC和RFC8888）转换为确认（Acknowledgments）。
// Acknowledgments是Pion中拥塞控制器理解的通用格式。
type FeedbackAdapter struct {
	lock    sync.Mutex       // 互斥锁，保护并发访问
	history *feedbackHistory // 历史记录，缓存已发送的包信息
}

// NewFeedbackAdapter 返回一个新的FeedbackAdapter实例。
func NewFeedbackAdapter() *FeedbackAdapter {
	// 创建一个能缓存250个包历史的适配器
	return &FeedbackAdapter{history: newFeedbackHistory(250)}
}

// onSentRFC8888 处理RFC8888格式包的发送事件
func (f *FeedbackAdapter) onSentRFC8888(ts time.Time, header *rtp.Header, size int) error {
	f.lock.Lock()
	defer f.lock.Unlock()

	// 将包信息添加到历史记录
	f.history.add(Acknowledgment{
		SequenceNumber: header.SequenceNumber, // RTP序列号
		SSRC:           header.SSRC,           // 同步源标识符
		Size:           size,                  // 包大小（不包括RTP头）
		Departure:      ts,                    // 发送时间戳
		Arrival:        time.Time{},           // 接收时间戳（初始为空）
		ECN:            0,                     // 显式拥塞通知（初始为0）
	})

	return nil
}

// onSentTWCC 处理TWCC（传输层拥塞控制）格式包的发送事件
func (f *FeedbackAdapter) onSentTWCC(ts time.Time, extID uint8, header *rtp.Header, size int) error {
	// 从RTP头扩展中获取传输层序列号
	sequenceNumber := header.GetExtension(extID) //查看rtp头部里是否有twcc拓展标记
	var tccExt rtp.TransportCCExtension
	err := tccExt.Unmarshal(sequenceNumber)
	if err != nil {
		return errMissingTWCCExtension
	}

	f.lock.Lock()
	defer f.lock.Unlock()

	// 将包信息添加到历史记录,收到反馈后把数据保存到Arrival
	f.history.add(Acknowledgment{ //记录到本地当收到rtcp反馈后拿来计算gcc
		SequenceNumber: tccExt.TransportSequence,    // TWCC传输序列号
		SSRC:           0,                           // TWCC不需要SSRC
		Size:           header.MarshalSize() + size, // 总大小（RTP头+载荷）
		Departure:      ts,                          // 发送时间戳
		Arrival:        time.Time{},                 // 接收时间戳（初始为空）
		ECN:            0,                           // 显式拥塞通知（初始为0）
	})

	return nil
}

// OnSent 记录发出的数据包及其发送时间，以便后续映射到确认信息。
func (f *FeedbackAdapter) OnSent(ts time.Time, header *rtp.Header, size int, attributes interceptor.Attributes) error {
	// 检查是否有TWCC扩展ID
	hdrExtensionID := attributes.Get(TwccExtensionAttributesKey)
	id, ok := hdrExtensionID.(uint8)
	if ok && hdrExtensionID != 0 {
		// 如果有TWCC扩展，使用TWCC处理
		return f.onSentTWCC(ts, id, header, size)
	}

	// 否则使用RFC8888格式处理,RFC 8888 并不存在,他并没有什么太大用处
	return f.onSentRFC8888(ts, header, size)
}

// unpackRunLengthChunk 解析TWCC反馈中的运行长度编码块他和StatusVectorChunk不一样,StatusVectorChunk是数组,他不是,他压缩了一些直接返回一块数据的结果
func (f *FeedbackAdapter) unpackRunLengthChunk(
	start uint16, refTime time.Time, chunk *rtcp.RunLengthChunk, deltas []*rtcp.RecvDelta,
) (consumedDeltas int, nextRef time.Time, acks []Acknowledgment, err error) {
	result := make([]Acknowledgment, chunk.RunLength) //预分配结果数组
	deltaIndex := 0

	end := start + chunk.RunLength
	resultIndex := 0

	// 遍历这个块中的所有序列号
	for i := start; i != end; i++ { //start 到 start + RunLength - 1
		key := feedbackHistoryKey{
			ssrc:           0, // TWCC不使用SSRC
			sequenceNumber: i,
		}

		// 从历史记录中查找对应的包 在onSentTWCC里保存的有
		if ack, ok := f.history.get(key); ok {
			// 如果包被接收到（不是丢失状态）
			if chunk.PacketStatusSymbol != rtcp.TypeTCCPacketNotReceived {
				if len(deltas)-1 < deltaIndex { //索引越界
					return deltaIndex, refTime, result, errInvalidFeedback //目的：尽量保留已解析的有效数据，同时报告错误
				}
				// 计算接收时间
				refTime = refTime.Add(time.Duration(deltas[deltaIndex].Delta) * time.Microsecond) //把当前收到的反馈的记录的rtp包数据里的时间转成绝对时间并且累加,refTime在外面已经通过序列号算出来过ntp时间
				ack.Arrival = refTime
				deltaIndex++
			}
			result[resultIndex] = ack //关键,就是把数据保存到这里面了
		}
		resultIndex++
	}

	return deltaIndex, refTime, result, nil //将 TWCC RTCP 反馈中的一个 Run-Length 压缩块，解码为一组带有接收时间（Arrival Time）的 Acknowledgment 对象
}

// unpackStatusVectorChunk 解析TWCC反馈中的状态向量编码块
func (f *FeedbackAdapter) unpackStatusVectorChunk(
	start uint16, refTime time.Time, chunk *rtcp.StatusVectorChunk, deltas []*rtcp.RecvDelta,
) (consumedDeltas int, nextRef time.Time, acks []Acknowledgment, err error) {
	result := make([]Acknowledgment, len(chunk.SymbolList))
	deltaIndex := 0
	resultIndex := 0

	// 遍历状态向量中的每个符号 ,他是便利每一个chunk,因为他的chunk是数组
	for i, symbol := range chunk.SymbolList {
		key := feedbackHistoryKey{
			ssrc:           0,                 // TWCC不使用SSRC
			sequenceNumber: start + uint16(i), //nolint:gosec // G115
		}

		// 从历史记录中查找对应的包
		if ack, ok := f.history.get(key); ok {
			// 如果包被接收到（不是丢失状态）
			if symbol != rtcp.TypeTCCPacketNotReceived {
				if len(deltas)-1 < deltaIndex {
					return deltaIndex, refTime, result, errInvalidFeedback
				}
				// 计算接收时间
				refTime = refTime.Add(time.Duration(deltas[deltaIndex].Delta) * time.Microsecond)
				ack.Arrival = refTime
				deltaIndex++
			}
			result[resultIndex] = ack
		}
		resultIndex++
	}

	return deltaIndex, refTime, result, nil
}

// OnTransportCCFeedback 将传入的TWCC RTCP包反馈转换为确认信息。
func (f *FeedbackAdapter) OnTransportCCFeedback(
	_ time.Time, feedback *rtcp.TransportLayerCC,
) ([]Acknowledgment, error) {
	f.lock.Lock()
	defer f.lock.Unlock()

	result := []Acknowledgment{}
	index := feedback.BaseSequenceNumber                                                      // 基础序列号当前处理的 TWCC 序列号（从 BaseSequenceNumber 开始）
	refTime := time.Time{}.Add(time.Duration(feedback.ReferenceTime) * 64 * time.Millisecond) // 参考时间将 24-bit ReferenceTime 转为 Go time.Time（基准时间）
	recvDeltas := feedback.RecvDeltas                                                         // 接收时间差列表接收时间差数组（后续会被逐步消费）

	// 遍历所有的包块 一个 rtcp.TransportLayerCC 反馈包
	// 处理的是一个还是多个 RTCP 反馈？
	// 一个 rtcp.TransportLayerCC 反馈包
	// 为什么有多个 chunk？
	// TWCC 用多块压缩方式高效描述一段连续包的状态
	// index、refTime、recvDeltas 为什么要更新？
	// 为了在 同一个反馈包内 正确衔接多个 chunk 的解析状态
	// 最终 result 包含什么？
	// 该 RTCP 反馈中 所有包的 Acknowledgment（含到达时间）
	for _, chunk := range feedback.PacketChunks {
		switch chunk := chunk.(type) {
		case *rtcp.RunLengthChunk: //RunLengthChunk连续多个包状态相同（如连续收到 10 个包）用 1 个符号 + 重复次数表示
			// 处理运行长度编码块
			n, nextRefTime, acks, err := f.unpackRunLengthChunk(index, refTime, chunk, recvDeltas)
			if err != nil {
				return nil, err
			}
			refTime = nextRefTime //从这行开始就是前一块已经处理好了处理下一个块的时间
			result = append(result, acks...)
			recvDeltas = recvDeltas[n:]            //从这行开始就是前一块已经处理好了处理下一个块数据
			index = uint16(int(index) + len(acks)) //nolint:gosec // G115 //从这行开始就是前一块已经处理好了处理下一个编号
		case *rtcp.StatusVectorChunk:
			// 处理状态向量编码块
			n, nextRefTime, acks, err := f.unpackStatusVectorChunk(index, refTime, chunk, recvDeltas)
			if err != nil {
				return nil, err
			}
			refTime = nextRefTime
			result = append(result, acks...)
			recvDeltas = recvDeltas[n:]
			index = uint16(int(index) + len(acks)) //nolint:gosec // G115
		default:
			return nil, errInvalidFeedback
		}
	}

	return result, nil
}

// OnRFC8888Feedback 将传入的拥塞控制反馈RTCP包转换为确认信息。
func (f *FeedbackAdapter) OnRFC8888Feedback(_ time.Time, feedback *rtcp.CCFeedbackReport) []Acknowledgment {
	f.lock.Lock()
	defer f.lock.Unlock()

	result := []Acknowledgment{}
	// 将报告时间戳转换为时间
	referenceTime := ntp.ToTime(uint64(feedback.ReportTimestamp) << 16)

	// 遍历所有报告块
	for _, rb := range feedback.ReportBlocks {
		// 遍历报告块中的所有度量块
		for i, mb := range rb.MetricBlocks {
			sequenceNumber := rb.BeginSequence + uint16(i) //nolint:gosec // G115
			key := feedbackHistoryKey{
				ssrc:           rb.MediaSSRC,   // 媒体SSRC
				sequenceNumber: sequenceNumber, // 序列号
			}

			// 从历史记录中查找对应的包
			if ack, ok := f.history.get(key); ok {
				if mb.Received {
					// 计算到达时间偏移
					delta := time.Duration((float64(mb.ArrivalTimeOffset) / 1024.0) * float64(time.Second))
					ack.Arrival = referenceTime.Add(-delta) // 设置接收时间
					ack.ECN = mb.ECN                        // 设置显式拥塞通知
				}
				result = append(result, ack)
			}
		}
	}

	return result
}

// feedbackHistoryKey 用于在历史记录中查找包的键
type feedbackHistoryKey struct {
	ssrc           uint32 // 同步源标识符
	sequenceNumber uint16 // 序列号
}

// feedbackHistory 维护已发送包的历史记录，使用LRU缓存策略
type feedbackHistory struct {
	size      int                                  // 缓存大小
	evictList *list.List                           // LRU淘汰列表
	items     map[feedbackHistoryKey]*list.Element // 包索引映射
}

// newFeedbackHistory 创建一个新的反馈历史记录
func newFeedbackHistory(size int) *feedbackHistory {
	return &feedbackHistory{
		size:      size,
		evictList: list.New(),
		items:     make(map[feedbackHistoryKey]*list.Element),
	}
}

// get 从历史记录中获取包信息
func (f *feedbackHistory) get(key feedbackHistoryKey) (Acknowledgment, bool) {
	ent, ok := f.items[key]
	if ok {
		if ack, ok := ent.Value.(Acknowledgment); ok {
			// 将该项移到列表前面（更新为最近使用）
			f.evictList.MoveToFront(ent)
			return ack, true
		}
	}

	return Acknowledgment{}, false
}

// add 向历史记录中添加新的包信息
func (f *feedbackHistory) add(ack Acknowledgment) {
	key := feedbackHistoryKey{
		ssrc:           ack.SSRC,
		sequenceNumber: ack.SequenceNumber,
	}

	// 检查是否已存在
	if ent, ok := f.items[key]; ok {
		// 如果存在，移到前面并更新值
		f.evictList.MoveToFront(ent)
		ent.Value = ack
		return
	}

	// 添加新项
	ent := f.evictList.PushFront(ack)
	f.items[key] = ent

	// 如果超过大小限制，淘汰最旧的项
	if f.evictList.Len() > f.size {
		f.removeOldest()
	}
}

// removeOldest 移除历史记录中最旧的项
func (f *feedbackHistory) removeOldest() {
	if ent := f.evictList.Back(); ent != nil {
		f.evictList.Remove(ent)
		if ack, ok := ent.Value.(Acknowledgment); ok {
			key := feedbackHistoryKey{
				ssrc:           ack.SSRC,
				sequenceNumber: ack.SequenceNumber,
			}
			delete(f.items, key)
		}
	}
}
