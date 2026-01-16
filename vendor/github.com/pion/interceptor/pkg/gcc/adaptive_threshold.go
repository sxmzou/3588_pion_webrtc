// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"time"
)

const (
	maxDeltas = 60  // 最大延迟差值数量，用于阈值计算
)

// adaptiveThresholdOption 自适应阈值选项类型
type adaptiveThresholdOption func(*adaptiveThreshold)

// setInitialThreshold 设置初始阈值
func setInitialThreshold(t time.Duration) adaptiveThresholdOption {
	return func(at *adaptiveThreshold) {
		at.thresh = t
	}
}

// adaptiveThreshold 实现一个根据当前测量/估计值持续自适应的阈值
// 这是GCC算法的关键组件，用于检测网络拥塞
//
// 设计目的：
// 1. 避免在有并发TCP流时GCC被饿死（允许更大的排队延迟）
// 2. 当测量/估计值增加时，阈值需要相应调整
// 3. 实现"快增慢减"策略：
//    - 测量值在[-thresh, thresh]之外时，阈值快速增加
//    - 测量值在[-thresh, thresh]之内时，阈值缓慢减少
//
// 参考：
// - https://datatracker.ietf.org/doc/html/draft-ietf-rmcat-gcc-02#section-5.4
// - https://c3lab.poliba.it/images/6/65/Gcc-analysis.pdf
type adaptiveThreshold struct {
	thresh                 time.Duration  // 当前阈值
	overuseCoefficientUp   float64        // 上升系数（快速增加：0.01）
	overuseCoefficientDown float64        // 下降系数（缓慢减少：0.00018）
	min                    time.Duration  // 最小阈值：6ms
	max                    time.Duration  // 最大阈值：600ms
	lastUpdate             time.Time      // 上次更新时间
	numDeltas              int            // 延迟差值计数
}

// newAdaptiveThreshold 创建新的自适应阈值
// 使用draft-ietf-rmcat-gcc-02中的默认值
func newAdaptiveThreshold(opts ...adaptiveThresholdOption) *adaptiveThreshold {
	at := &adaptiveThreshold{
		thresh:                 time.Duration(12500 * float64(time.Microsecond)), // 12.5ms初始阈值
		overuseCoefficientUp:   0.01,      // 快速增加系数
		overuseCoefficientDown: 0.00018,   // 缓慢减少系数（比上升系数慢约55倍）
		min:                    6 * time.Millisecond,  // 最小阈值
		max:                    600 * time.Millisecond, // 最大阈值
		lastUpdate:             time.Time{}, // 初始化时间
		numDeltas:              0,          // 初始计数
	}

	// 应用选项
	for _, opt := range opts {
		opt(at)
	}

	return at
}

// compare 比较估计值与阈值，返回使用率状态
// 参数:
//   - estimate: 延迟估计值
//   - _: 未使用的参数（保持接口兼容性）
// 返回值:
//   - usage: 使用率状态（过载/正常/利用率低）
//   - t: 加权后的估计值
//   - thresh: 当前阈值
func (a *adaptiveThreshold) compare(estimate, _ time.Duration) (usage, time.Duration, time.Duration) {
	a.numDeltas++

	// 需要至少2个样本才能进行有效比较
	if a.numDeltas < 2 {
		return usageNormal, estimate, a.max
	}

	// 计算加权估计值（考虑历史样本）
	// 使用min(numDeltas, maxDeltas)作为权重，避免过度加权
	t := time.Duration(min(a.numDeltas, maxDeltas)) * estimate

	// 判断使用率状态
	use := usageNormal
	if t > a.thresh {
		use = usageOver    // 超过阈值：网络过载
	} else if t < -a.thresh {
		use = usageUnder  // 低于负阈值：利用率不足
	}

	// 保存当前阈值
	thresh := a.thresh

	// 更新自适应阈值
	a.update(t)

	return use, t, thresh
}

// update 更新自适应阈值
// 实现核心的"快增慢减"策略
func (a *adaptiveThreshold) update(estimate time.Duration) {
	now := time.Now()

	// 首次更新
	if a.lastUpdate.IsZero() {
		a.lastUpdate = now
	}

	// 取绝对值（阈值始终为正）
	absEstimate := time.Duration(math.Abs(float64(estimate.Microseconds()))) * time.Microsecond

	// 如果估计值远大于阈值，直接更新时间戳（可能是突发拥塞）
	// 15ms是容差范围，避免阈值过度反应
	if absEstimate > a.thresh+15*time.Millisecond {
		a.lastUpdate = now
		return
	}

	// 选择更新系数
	// 默认使用上升系数（快速增加）
	k := a.overuseCoefficientUp
	if absEstimate < a.thresh {
		// 如果估计值在阈值内，使用下降系数（缓慢减少）
		k = a.overuseCoefficientDown
	}

	// 限制时间差最大为100ms，避免单次更新过大
	maxTimeDelta := 100 * time.Millisecond
	timeDelta := time.Duration(
		min(int(now.Sub(a.lastUpdate).Milliseconds()), int(maxTimeDelta.Milliseconds())),
	) * time.Millisecond

	// 计算差值
	d := absEstimate - a.thresh

	// 计算增量：k × 差值 × 时间差
	// 这意味着：
	// - 差值越大，调整越快
	// - 时间间隔越长，调整越多
	add := k * float64(d.Milliseconds()) * float64(timeDelta.Milliseconds())

	// 更新阈值
	a.thresh += time.Duration(add*1000) * time.Microsecond

	// 限制阈值范围
	a.thresh = clampDuration(a.thresh, a.min, a.max)

	// 更新时间戳
	a.lastUpdate = now
}
