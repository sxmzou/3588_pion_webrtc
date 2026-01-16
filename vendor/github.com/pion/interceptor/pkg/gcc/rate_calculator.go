// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

// 速率计算器实现
// 该模块通过滑动窗口算法计算接收速率（吞吐量）
// 用于GCC算法中的速率控制部分

import (
	"time"

	"github.com/pion/interceptor/internal/cc"
)

// rateCalculator 速率计算器
// 使用滑动窗口算法计算在指定时间窗口内接收到的数据速率
type rateCalculator struct {
	window time.Duration // 时间窗口大小（通常为500ms）
}

// newRateCalculator 创建一个新的速率计算器
// 参数window：时间窗口大小，用于计算平均速率
func newRateCalculator(window time.Duration) *rateCalculator {
	return &rateCalculator{
		window: window,
	}
}

// run 启动速率计算器的主循环
// 该方法从输入通道读取ACK确认信息，计算接收速率并通过回调函数输出
func (c *rateCalculator) run(in <-chan []cc.Acknowledgment, onRateUpdate func(int)) {
	var history []cc.Acknowledgment // 保存窗口内的ACK历史记录
	init := false                    // 是否已初始化
	sum := 0                         // 窗口内数据包总大小（字节）

	// 持续处理输入的ACK信息
	for acks := range in {
		for _, next := range acks {
			// 忽略未到达的包
			if next.Arrival.IsZero() {
				continue
			}

			// 将新包添加到历史记录
			history = append(history, next)
			sum += next.Size // 累加数据大小

			// 第一个包的特殊处理
			if !init {
				init = true
				// 由于只有一个包，无法计算时间窗口，
				// 直接将包大小作为速率（转换为比特率）
				onRateUpdate(next.Size * 8)
				continue
			}

			// 滑动窗口：移除超出窗口的旧数据
			del := 0 // 需要删除的元素数量
			for _, ack := range history {
				// 计算窗口边界：当前包到达时间减去窗口大小
				deadline := next.Arrival.Add(-c.window)
				// 如果包在窗口外，需要删除
				if !ack.Arrival.Before(deadline) {
					break
				}
				del++
				sum -= ack.Size // 从总和中减去被移除包的大小
			}
			history = history[del:] // 更新历史记录

			// 如果窗口内没有数据，速率为0
			if len(history) == 0 {
				onRateUpdate(0)
				continue
			}

			// 计算窗口时间跨度
			dt := next.Arrival.Sub(history[0].Arrival)
			// 转换为比特数
			bits := 8 * sum
			// 计算速率：比特数 / 时间秒数 = bps
			rate := int(float64(bits) / dt.Seconds())
			// 通过回调函数输出速率
			onRateUpdate(rate)
		}
	}
}
