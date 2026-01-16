// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import (
	"fmt"
	"sync"

	"github.com/pion/interceptor/internal/rtpbuffer"
)

// receiveLog 用于跟踪接收到的 RTP 包序列号
// 使用位图来高效记录哪些包已经接收，哪些包丢失
// 支持循环缓冲区以处理序列号回绕（16位序列号的溢出）
type receiveLog struct {
	packets         []uint64 // 位图数组，每个 uint64 记录64个包的接收状态
	size            uint16   // 缓冲区大小，必须是2的幂（64-32768）
	end             uint16   // 最新处理的序列号
	started         bool     // 是否已开始记录
	lastConsecutive uint16   // 最后一个连续接收的包序列号
	m               sync.RWMutex // 读写锁，保护并发访问
}

// newReceiveLog 创建一个新的接收日志实例
// size 参数指定缓冲区大小，必须是2的幂（64、128、256...32768）
func newReceiveLog(size uint16) (*receiveLog, error) {
	allowedSizes := make([]uint16, 0)
	correctSize := false
	// 检查大小是否为2的幂，范围在 2^6 到 2^15 之间
	for i := 6; i < 16; i++ {
		if size == 1<<i {
			correctSize = true
			break
		}
		// 收集所有有效的大小值，用于错误提示
		allowedSizes = append(allowedSizes, 1<<i)
	}

	if !correctSize {
		return nil, fmt.Errorf("%w: %d is not a valid size, allowed sizes: %v", ErrInvalidSize, size, allowedSizes)
	}

	return &receiveLog{
		packets: make([]uint64, size/64), // 每个uint64记录64个包的状态
		size:    size,
	}, nil
}

// add 添加一个已接收的包序列号到日志中
// 处理序列号回绕和乱序到达的情况
func (s *receiveLog) add(seq uint16) {
	s.m.Lock()
	defer s.m.Unlock()

	// 首次添加包，初始化状态
	if !s.started {
		s.setReceived(seq)
		s.end = seq
		s.started = true
		s.lastConsecutive = seq
		return
	}

	// 计算新序列号与当前结束位置的差值
	// 处理16位序列号的无符号运算和回绕
	diff := seq - s.end
	switch {
	case diff == 0:
		// 重复的包，忽略
		return
	case diff < rtpbuffer.Uint16SizeHalf:
		// 正差值，表示 seq > end（考虑了回绕的情况）
		// 清除 end 到 seq 之间的旧包（这些位置可能包含很久以前的包）
		for i := s.end + 1; i != seq; i++ {
			s.delReceived(i)
		}
		s.end = seq

		// 更新最后连续接收的序列号
		if s.lastConsecutive+1 == seq {
			s.lastConsecutive = seq
		} else if seq-s.lastConsecutive > s.size {
			// 如果距离太远，重新计算 lastConsecutive
			s.lastConsecutive = seq - s.size
			s.fixLastConsecutive() // 修复可能存在的有效包
		}
	case s.lastConsecutive+1 == seq:
		// 负差值，表示 seq < end（乱序到达）
		// 这个包是缺失包的填充
		s.lastConsecutive = seq
		s.fixLastConsecutive() // 查找 seq 之后的其他有效包
	}

	// 标记此序列号为已接收
	s.setReceived(seq)
}

// get 检查指定序列号的包是否已被接收
// 返回 true 表示已接收，false 表示未接收或已超出缓冲区范围
func (s *receiveLog) get(seq uint16) bool {
	s.m.RLock()
	defer s.m.RUnlock()

	// 计算序列号与当前结束位置的差值
	diff := s.end - seq
	if diff >= rtpbuffer.Uint16SizeHalf {
		// 差值太大，表示序列号太旧（在缓冲区之前）
		return false
	}

	if diff >= s.size {
		// 超出缓冲区大小范围
		return false
	}

	return s.getReceived(seq)
}

// missingSeqNumbers 获取缺失的包序列号列表
// skipLastN: 跳过最后 N 个包（因为它们可能还在传输中）
// missingPacketSeqNums: 预分配的切片，用于存储缺失的序列号
// 返回实际缺失的序列号列表（切片的子集）
func (s *receiveLog) missingSeqNumbers(skipLastN uint16, missingPacketSeqNums []uint16) []uint16 {
	s.m.RLock()
	defer s.m.RUnlock()

	// 计算需要检查的范围，跳过最后的 N 个包
	until := s.end - skipLastN
	if until-s.lastConsecutive >= rtpbuffer.Uint16SizeHalf {
		// 发生回绕，until < lastConsecutive
		return nil
	}

	// 从最后连续的包开始，查找所有缺失的包
	c := 0
	for i := s.lastConsecutive + 1; i != until+1; i++ {
		if !s.getReceived(i) {
			missingPacketSeqNums[c] = i
			c++
		}
	}

	return missingPacketSeqNums[:c]
}

// setReceived 在位图中标记指定序列号为已接收
// 使用位操作来高效地设置状态
func (s *receiveLog) setReceived(seq uint16) {
	pos := seq % s.size
	s.packets[pos/64] |= 1 << (pos % 64)
}

// delReceived 在位图中清除指定序列号的接收状态
// 当包超出缓冲区范围时调用
func (s *receiveLog) delReceived(seq uint16) {
	pos := seq % s.size
	s.packets[pos/64] &^= 1 << (pos % 64)
}

// getReceived 检查位图中指定序列号是否已标记为接收
// 使用位操作来高效地查询状态
func (s *receiveLog) getReceived(seq uint16) bool {
	pos := seq % s.size
	return (s.packets[pos/64] & (1 << (pos % 64))) != 0
}

// fixLastConsecutive 修复最后连续接收的序列号
// 从当前 lastConsecutive+1 开始，查找所有连续已接收的包
// 用于处理乱序包到达后更新连续状态
func (s *receiveLog) fixLastConsecutive() {
	i := s.lastConsecutive + 1
	// 查找从当前位置到 end 之间所有连续的已接收包
	for ; i != s.end+1 && s.getReceived(i); i++ { //nolint:revive
		// 继续查找下一个连续包
	}
	// 更新最后连续的序列号
	s.lastConsecutive = i - 1
}
