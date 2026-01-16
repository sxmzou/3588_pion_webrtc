// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"time"
)

// estimator 估计器接口，用于平滑延迟测量
type estimator interface {
	updateEstimate(measurement time.Duration) time.Duration
}

// estimatorFunc 函数类型的估计器实现
type estimatorFunc func(time.Duration) time.Duration

func (f estimatorFunc) updateEstimate(d time.Duration) time.Duration {
	return f(d)
}

// slopeEstimator 斜率估计器，用于计算网络延迟变化趋势
// GCC算法的核心组件，通过计算组间延迟变化(IGDV)来检测网络拥塞
type slopeEstimator struct {
	estimator                         // 嵌入估计器（通常是卡尔曼滤波器）
	init             bool             // 是否已初始化
	group            arrivalGroup     // 上一个到达组
	delayStatsWriter func(DelayStats) // 延迟统计写入器
}

// newSlopeEstimator 创建新的斜率估计器
func newSlopeEstimator(e estimator, dsw func(DelayStats)) *slopeEstimator {
	return &slopeEstimator{
		estimator:        e,
		delayStatsWriter: dsw,
	}
}

// onArrivalGroup 处理新的到达组
func (e *slopeEstimator) onArrivalGroup(ag arrivalGroup) {
	// 第一次调用，只保存组信息
	if !e.init {
		e.group = ag
		e.init = true
		return
	}

	// 计算组间延迟变化(IGDV)
	// IGDV = (接收时间差) - (发送时间差)
	// 正值表示延迟增加（网络拥塞），负值表示延迟减少
	measurement := interGroupDelayVariation(e.group, ag)

	// 计算到达时间间隔
	delta := ag.arrival.Sub(e.group.arrival)

	// 更新当前组
	e.group = ag

	// 写入延迟统计信息
	e.delayStatsWriter(DelayStats{
		Measurement:      measurement,                   // 原始测量值(IGDV)
		Estimate:         e.updateEstimate(measurement), // 在 slope_estimator.go:62，卡尔曼滤波器的 updateEstimate 方法被调用：
		Threshold:        0,                             // 阈值(由adaptive_threshold设置)
		LastReceiveDelta: delta,                         // 接收间隔
		Usage:            0,                             // 使用率(由overuse_detector设置)
		State:            0,                             // 状态(由overuse_detector设置)
		TargetBitrate:    0,                             // 目标比特率(由rate_controller设置)
	})
}

// interGroupDelayVariation 计算组间延迟变化(Inter-Group Delay Variation)
// 这是GCC算法的核心计算，用于检测网络延迟趋势
// 参数:
//   - a: 前一个到达组
//   - b: 当前到达组
//
// 返回值:
//   - 正值: 延迟增加，可能发生拥塞
//   - 负值: 延迟减少，网络状况改善
//   - 接近0: 延迟稳定
func interGroupDelayVariation(a, b arrivalGroup) time.Duration {
	// IGDV = (当前组接收时间 - 前一组接收时间) - (当前组发送时间 - 前一组发送时间)
	// 简化: IGDV = 接收时间差 - 发送时间差
	//
	// 理解:
	// 如果网络没有排队，接收时间差应该约等于发送时间差，IGDV接近0
	// 如果网络出现拥塞，包在路由器排队，接收时间差会大于发送时间差，IGDV为正
	return b.arrival.Sub(a.arrival) - b.departure.Sub(a.departure)
}
