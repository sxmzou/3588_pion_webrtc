// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT
//  AIMD 在 GCC 中的体现

//   1. 乘性减少 (Multiplicative Decrease) - 快速响应拥塞

//   在 rate_controller.go 的 decrease() 函数中：

//   func (c *rateController) decrease() int {
//       // 乘法减少因子 beta = 0.85
//       target := int(beta * float64(c.latestReceivedRate))
//       return target
//   }

//   当检测到拥塞时，立即将速率降低到当前接收速率的 85%，这是典型的乘性减少。

//   2. 加性增长 (Additive Increase) - 探测可用带宽

//   GCC 实现了两种加性增长策略：

//   a) 指数增长模式（默认情况）

//   // 每秒 8% 的增长率
//   eta := math.Pow(1.08, math.Min(float64(now.Sub(c.lastUpdate).Milliseconds())/1000, 1.0))
//   rate := int(eta * float64(c.target))

//   这相当于一个加性的近似实现，每秒增加约 8%。

//   b) 稳定增长模式（网络稳定时）

//   // 基于响应时间的增量
//   alpha := 0.5 * math.Min(float64(now.Sub(c.lastUpdate).Milliseconds())/float64(responseTime.Milliseconds()), 1.0)
//   increase := int(math.Max(1000.0, alpha*expectedPacketSizeBits))
//   return int(math.Min(float64(c.target+increase), 1.5*float64(c.latestReceivedRate)))

//   这里使用固定增量（基于包大小和响应时间），是真正的加性增长。

//   3. 状态机控制

//   在 onDelayStats() 函数中，通过状态机控制 AIMD 行为：

//   switch c.delayStats.State {
//   case stateIncrease:
//       // 加性增长
//       c.target = clampInt(c.increase(now), c.minBitrate, c.maxBitrate)

//   case stateDecrease:
//       // 乘性减少
//       c.target = clampInt(c.decrease(), c.minBitrate, c.maxBitrate)
//   }

package gcc

import (
	"math"
	"sync"
	"time"
)

const (
	decreaseEMAAlpha = 0.95 // 指数移动平均的alpha值，用于平滑降低速率
	beta             = 0.85 // 乘法减少因子，拥塞时降低到接收速率的85%
)

// rateController 速率控制器
// 实现GCC算法的AIMD（加性增长，乘性减少）策略
type rateController struct {
	now                  now // 时间函数接口
	initialTargetBitrate int // 初始目标比特率
	minBitrate           int // 最小比特率
	maxBitrate           int // 最大比特率

	dsWriter func(DelayStats) // 延迟统计写入器

	lock               sync.Mutex                // 互斥锁
	init               bool                      // 是否已初始化
	delayStats         DelayStats                // 延迟统计信息
	target             int                       // 当前目标比特率
	lastUpdate         time.Time                 // 上次更新时间
	lastState          state                     // 上次状态
	latestRTT          time.Duration             // 最新RTT
	latestReceivedRate int                       // 最新接收速率
	latestDecreaseRate *exponentialMovingAverage // 降低速率的指数移动平均
}

// exponentialMovingAverage 指数移动平均实现
// 用于统计和分析降低速率的模式
type exponentialMovingAverage struct {
	average      float64 // 平均值
	variance     float64 // 方差
	stdDeviation float64 // 标准差
}

// update 更新指数移动平均值
func (a *exponentialMovingAverage) update(value float64) {
	if a.average == 0.0 {
		// 首次更新，直接使用当前值
		a.average = value
	} else {
		// 计算与平均值的差值
		x := value - a.average
		// 更新平均值（使用指数加权）
		a.average += decreaseEMAAlpha * x
		// 更新方差
		a.variance = (1 - decreaseEMAAlpha) * (a.variance + decreaseEMAAlpha*x*x)
		// 计算标准差
		a.stdDeviation = math.Sqrt(a.variance)
	}
}

// newRateController 创建新的速率控制器
func newRateController(
	now now, initialTargetBitrate, minBitrate, maxBitrate int, dsw func(DelayStats),
) *rateController {
	return &rateController{
		now:                  now,
		initialTargetBitrate: initialTargetBitrate,
		minBitrate:           minBitrate,
		maxBitrate:           maxBitrate,
		dsWriter:             dsw,
		init:                 false,
		delayStats:           DelayStats{},
		target:               initialTargetBitrate,
		lastUpdate:           time.Time{},
		lastState:            stateIncrease,
		latestRTT:            0,
		latestReceivedRate:   0,
		latestDecreaseRate:   &exponentialMovingAverage{},
	}
}

// onReceivedRate 更新接收速率
func (c *rateController) onReceivedRate(rate int) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.latestReceivedRate = rate
}

// updateRTT 更新RTT
func (c *rateController) updateRTT(rtt time.Duration) {
	c.lock.Lock()
	defer c.lock.Unlock()
	c.latestRTT = rtt
}

// onDelayStats 处理延迟统计信息，执行速率控制 处理过载检测overuse_detector.go 穿过来的数据
func (c *rateController) onDelayStats(ds DelayStats) {
	now := time.Now()

	// 首次初始化
	if !c.init {
		c.delayStats = ds
		c.delayStats.State = stateIncrease // 初始状态为增加
		c.init = true
		return
	}

	// 更新延迟统计
	c.delayStats = ds
	// 根据使用率进行状态转换
	c.delayStats.State = c.delayStats.State.transition(ds.Usage)

	// 保持状态时不调整速率
	if c.delayStats.State == stateHold {
		return
	}

	var next DelayStats

	c.lock.Lock()
	//AIMD体现在这里
	// 根据状态调整速率
	switch c.delayStats.State {
	case stateHold:
		// 不应该发生，因为上面已经检查
	case stateIncrease:
		// 网络状况良好，增加速率
		c.target = clampInt(c.increase(now), c.minBitrate, c.maxBitrate)
		next = DelayStats{
			Measurement:      c.delayStats.Measurement,
			Estimate:         c.delayStats.Estimate,
			Threshold:        c.delayStats.Threshold,
			LastReceiveDelta: c.delayStats.LastReceiveDelta,
			Usage:            c.delayStats.Usage,
			State:            c.delayStats.State,
			TargetBitrate:    c.target,
		}

	case stateDecrease:
		// 检测到拥塞，降低速率
		c.target = clampInt(c.decrease(), c.minBitrate, c.maxBitrate)
		next = DelayStats{
			Measurement:      c.delayStats.Measurement,
			Estimate:         c.delayStats.Estimate,
			Threshold:        c.delayStats.Threshold,
			LastReceiveDelta: c.delayStats.LastReceiveDelta,
			Usage:            c.delayStats.Usage,
			State:            c.delayStats.State,
			TargetBitrate:    c.target,
		}
	}

	c.lock.Unlock()

	// 写入更新后的统计信息
	c.dsWriter(next)
}

// increase 实现加性增长策略
// 两种增长模式：
// 1. 稳定增长：当接收速率稳定时，使用基于响应时间的增量
// 2. 指数增长：默认情况下，每秒8%的增长率
func (c *rateController) increase(now time.Time) int {
	// 检查是否应该使用稳定增长策略
	// 条件：当前接收速率在历史降低速率的3个标准差范围内
	if c.latestDecreaseRate.average > 0 &&
		float64(c.latestReceivedRate) > c.latestDecreaseRate.average-3*c.latestDecreaseRate.stdDeviation &&
		float64(c.latestReceivedRate) < c.latestDecreaseRate.average+3*c.latestDecreaseRate.stdDeviation {
		// 稳定增长策略

		// 假设30fps，计算每帧的比特数
		bitsPerFrame := float64(c.target) / 30.0
		// 计算每帧的包数（假设最大包大小1200字节）
		packetsPerFrame := math.Ceil(bitsPerFrame / (1200 * 8))
		// 计算预期的包大小（比特）
		expectedPacketSizeBits := bitsPerFrame / packetsPerFrame

		// 计算响应时间（100ms基础 + RTT）
		// 		如果 RTT 很大（网络延迟高）：
		// responseTime 变大 → alpha 变小 → 每次增量 increase 变小 → 增长更保守，避免因反馈滞后导致过调（overshoot）和拥塞。
		// 如果 RTT 很小（网络延迟低）：
		// responseTime 较小 → alpha 更接近 0.5 → 允许更大的增量，更快逼近可用带宽。
		responseTime := 100*time.Millisecond + c.latestRTT
		// 计算alpha因子：考虑时间间隔与响应时间的比例
		alpha := 0.5 * math.Min(float64(now.Sub(c.lastUpdate).Milliseconds())/float64(responseTime.Milliseconds()), 1.0)
		// 计算增量：至少1000比特，或基于包大小的增量
		increase := int(math.Max(1000.0, alpha*expectedPacketSizeBits))
		c.lastUpdate = now

		// 限制最大增长不超过接收速率的1.5倍
		return int(math.Min(float64(c.target+increase), 1.5*float64(c.latestReceivedRate)))
	}

	// 指数增长策略：1.08^t（每秒8%的增长率）
	eta := math.Pow(1.08, math.Min(float64(now.Sub(c.lastUpdate).Milliseconds())/1000, 1.0))
	c.lastUpdate = now

	rate := int(eta * float64(c.target))

	// 最大增长限制：不超过接收速率的1.5倍 AIMD体现在这里
	received := int(1.5 * float64(c.latestReceivedRate))
	if rate > received && received > c.target {
		return received
	}

	// 不允许降低速率
	if rate < c.target {
		return c.target
	}

	return rate
}

// decrease 实现乘性减少策略  AIMD
// 当检测到拥塞时，快速降低速率到接收速率的85%（beta=0.85）
func (c *rateController) decrease() int {
	// 计算目标速率：beta × 接收速率
	target := int(beta * float64(c.latestReceivedRate))

	// 更新降低速率的统计信息
	c.latestDecreaseRate.update(float64(c.latestReceivedRate))
	c.lastUpdate = c.now()

	return target
}
