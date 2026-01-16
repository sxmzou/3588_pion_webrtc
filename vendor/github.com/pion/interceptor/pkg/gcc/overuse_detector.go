// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"time"
)

// threshold 阈值接口，用于比较延迟估计值
type threshold interface {
	compare(estimate time.Duration, delta time.Duration) (usage, time.Duration, time.Duration)
}

// overuseDetector 过载检测器
// 这是GCC算法的关键组件，负责检测网络拥塞
//
// 设计目标：
// 1. 检测延迟持续增长的趋势（网络拥塞的标志）
// 2. 使用时间滞后机制避免误判（防止短期波动触发拥塞控制）
// 3. 需要连续多个样本确认拥塞，提高可靠性
type overuseDetector struct {
	threshold   threshold     // 阈值比较器（通常是adaptiveThreshold）
	overuseTime time.Duration // 确认过载所需的最短时间

	dsWriter func(DelayStats) // 延迟统计写入器

	lastEstimate       time.Duration // 上次延迟估计值
	lastUpdate         time.Time     // 上次更新时间
	increasingDuration time.Duration // 延迟持续增长的时间
	increasingCounter  int           // 延迟增长的计数器
}

// newOveruseDetector 创建新的过载检测器
func newOveruseDetector(thresh threshold, overuseTime time.Duration, dsw func(DelayStats)) *overuseDetector {
	return &overuseDetector{
		threshold:          thresh,
		overuseTime:        overuseTime, // 通常设置为10ms以上，避免误判
		dsWriter:           dsw,
		lastEstimate:       0,          // 初始估计
		lastUpdate:         time.Now(), // 初始化时间
		increasingDuration: 0,          // 初始为0
		increasingCounter:  0,          // 初始计数为0
	}
}

// onDelayStats 处理延迟统计信息，检测网络拥塞
// 实现了带有滞后机制的过载检测算法
func (d *overuseDetector) onDelayStats(ds DelayStats) {
	now := time.Now()
	delta := now.Sub(d.lastUpdate)
	d.lastUpdate = now

	// 使用阈值比较器判断当前网络状态，初步判断thresholdUse （usageOver / usageNormal / usageUnder） estimate：卡尔曼滤波里
	thresholdUse, estimate, currentThreshold := d.threshold.compare(ds.Estimate, ds.LastReceiveDelta) //ds就是slope_estimator.go:62里的e.delayStatsWriter(DelayStats包含卡尔曼滤波值

	// 默认状态为正常
	use := usageNormal

	// 处理过载情况（延迟持续增长）
	if thresholdUse == usageOver { //nolint:nestif
		// 累计增长时间和计数
		if d.increasingDuration == 0 {
			// 第一次检测到过载，从当前时间间隔的一半开始累计
			// 这提供了一个缓冲期，避免立即触发因为可能是刚开始误判
			d.increasingDuration = delta / 2
		} else {
			// 增加累计时间
			d.increasingDuration += delta
		}

		// 增加过载计数
		d.increasingCounter++

		// 判断是否满足过载条件：
		// 1. 如果overuseTime为0（特殊模式），只需要超过1个样本
		// 2. 否则需要累计时间超过阈值且样本数超过1，连续一段时间当前的延时大于上一次延时
		if (d.overuseTime == 0 && d.increasingCounter > 1) ||
			(d.increasingDuration > d.overuseTime && d.increasingCounter > 1) {
			// 额外检查：确保延迟确实在增长
			if estimate > d.lastEstimate {
				use = usageOver
			}
		}
	}

	// 处理利用率不足情况（延迟持续减少）
	if thresholdUse == usageUnder {
		// 立即重置过载计数器
		d.increasingCounter = 0
		d.increasingDuration = 0
		use = usageUnder
	}

	// 处理正常情况（延迟稳定）
	if thresholdUse == usageNormal {
		// 重置过载计数器
		d.increasingDuration = 0
		d.increasingCounter = 0
		use = usageNormal
	}

	// 保存当前估计值，用于下次比较
	d.lastEstimate = estimate

	// 写入更新后的统计信息
	d.dsWriter(DelayStats{
		Measurement:      ds.Measurement,      // 原始测量值
		Estimate:         estimate,            // 滤波后的估计值
		Threshold:        currentThreshold,    // 当前阈值
		LastReceiveDelta: ds.LastReceiveDelta, // 接收时间差
		Usage:            use,                 // 使用率状态（过载/正常/不足）
		State:            0,                   // 状态（由rate_controller设置）
		TargetBitrate:    0,                   // 目标比特率（由rate_controller设置）
	})
}
