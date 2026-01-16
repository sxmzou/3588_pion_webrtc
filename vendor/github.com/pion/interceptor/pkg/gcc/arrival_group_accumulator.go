// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

// 到达组累加器实现
// 该模块负责将接收到的数据包按照时间间隔分组，以便进行延迟分析
// 分组可以减少网络噪声对延迟测量的影响

import (
	"time"

	"github.com/pion/interceptor/internal/cc"
)

// arrivalGroupAccumulator 数据包到达组累加器
// 它根据包的发送和接收时间间隔将包分组
type arrivalGroupAccumulator struct {
	interDepartureThreshold          time.Duration // 包间发送时间阈值（5ms）
	interArrivalThreshold            time.Duration // 包间接收时间阈值（5ms）
	interGroupDelayVariationTreshold time.Duration // 组间延迟变化阈值（0）
}

// newArrivalGroupAccumulator 创建一个新的到达组累加器
// 包组时间差设置为5ms，这是GCC算法的标准配置
func newArrivalGroupAccumulator() *arrivalGroupAccumulator {
	return &arrivalGroupAccumulator{
		interDepartureThreshold:          5 * time.Millisecond, // 发送时间间隔阈值
		interArrivalThreshold:            5 * time.Millisecond, // 接收时间间隔阈值
		interGroupDelayVariationTreshold: 0,                    // 组间延迟变化阈值
	}
}

// run 启动到达组累加器的主循环
// 该方法从输入通道读取ACK确认信息，并将包分组后通过回调函数输出
func (a *arrivalGroupAccumulator) run(in <-chan []cc.Acknowledgment, agWriter func(arrivalGroup)) {
	init := false           // 是否已初始化第一个组
	group := arrivalGroup{} // 当前处理的包组

	// 持续处理输入的ACK信息
	for acks := range in {
		for _, next := range acks {
			// 如果是第一个包，创建新的组
			if !init {
				group = newArrivalGroup(next)
				init = true
				continue
			}

			// 忽略乱序到达的包
			if next.Arrival.Before(group.arrival) {
				continue
			}

			// 只处理发送时间晚于当前组最后一个包的包
			if next.Departure.After(group.departure) {
				// 判断条件1：包间发送时间间隔
				// 在突发时间间隔内发送的包序列构成一个组
				if interDepartureTimePkt(group, next) <= a.interDepartureThreshold {
					group.add(next)
					continue
				}

				// 判断条件2：包间接收时间间隔和组间延迟变化，于当前组第一个包的接收时间差小于5ms
				// 如果包的接收间隔小于突发时间且组间延迟变化小于0，
				// 则认为该包属于当前组这两个条件共同作用，目的是：在发送时间不连续但网络行为一致的情况下，仍保留包在同一组内，避免过度分组造成噪声。
				if interArrivalTimePkt(group, next) <= a.interArrivalThreshold &&
					interGroupDelayVariationPkt(group, next) < a.interGroupDelayVariationTreshold {
					group.add(next)
					continue
				}

				// 如果都不满足条件，输出当前组并开始新组
				agWriter(group)
				group = newArrivalGroup(next)
			}
		}
	}
}

// interArrivalTimePkt 计算包与组之间的接收时间间隔
// 返回新包的接收时间与组第一个包的接收时间差
func interArrivalTimePkt(group arrivalGroup, ack cc.Acknowledgment) time.Duration {
	return ack.Arrival.Sub(group.arrival)
}

// interDepartureTimePkt 计算包与组之间的发送时间间隔
// 返回新包的发送时间与组最后一个包的发送时间差
func interDepartureTimePkt(group arrivalGroup, ack cc.Acknowledgment) time.Duration {
	if len(group.packets) == 0 {
		return 0
	}

	return ack.Departure.Sub(group.departure) //计算ack相比group.departure当前组最后一个包晚发送了多久，5ms内都是同一组的
}

// interGroupDelayVariationPkt 计算组间延迟变化（IGDV）
// IGDV = (接收时间差) - (发送时间差)
// 这是GCC算法的核心指标，用于检测网络拥塞：
// - IGDV > 0：网络延迟增加，可能发生拥塞
// - IGDV < 0：网络延迟减少，网络状况改善
// - IGDV ≈ 0：网络稳定
func interGroupDelayVariationPkt(group arrivalGroup, ack cc.Acknowledgment) time.Duration {
	return ack.Arrival.Sub(group.arrival) - ack.Departure.Sub(group.departure)
}
