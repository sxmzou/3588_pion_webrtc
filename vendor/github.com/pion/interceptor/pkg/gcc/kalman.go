// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"time"
)

const (
	chi = 0.001 // 卡尔曼滤波器的自适应系数，控制测量不确定性的更新速度
)

// kalmanOption 卡尔曼滤波器选项类型
type kalmanOption func(*kalman)

// kalman 卡尔曼滤波器实现，用于平滑延迟测量
//
// 卡尔曼滤波器在GCC中的作用：
// 1. 平滑组间延迟变化(IGDV)测量值，减少噪声影响
// 2. 提供更稳定的延迟估计，避免过载检测器的频繁误判
// 3. 动态调整测量不确定性，适应不同网络条件
type kalman struct {
	gain                   float64       // 卡尔曼增益，决定对测量的信任度
	estimate               time.Duration // 当前延迟估计值
	processUncertainty     float64       // 过程噪声方差(Q_i)，模型不确定性
	estimateError          float64       // 估计误差方差，当前估计的不确定性
	measurementUncertainty float64       // 测量噪声方差，测量的不确定性

	disableMeasurementUncertaintyUpdates bool // 是否禁用测量不确定性的动态更新
}

// initEstimate 设置初始估计值
func initEstimate(e time.Duration) kalmanOption {
	return func(k *kalman) {
		k.estimate = e
	}
}

// initProcessUncertainty 设置初始过程不确定性
func initProcessUncertainty(p float64) kalmanOption {
	return func(k *kalman) {
		k.processUncertainty = p
	}
}

// initEstimateError 设置初始估计误差
func initEstimateError(e float64) kalmanOption {
	return func(k *kalman) {
		k.estimateError = e * e // 转换为方差
	}
}

// initMeasurementUncertainty 设置初始测量不确定性
func initMeasurementUncertainty(u float64) kalmanOption {
	return func(k *kalman) {
		k.measurementUncertainty = u
	}
}

// setDisableMeasurementUncertaintyUpdates 设置是否禁用测量不确定性更新
func setDisableMeasurementUncertaintyUpdates(b bool) kalmanOption {
	return func(k *kalman) {
		k.disableMeasurementUncertaintyUpdates = b
	}
}

// newKalman 创建新的卡尔曼滤波器
func newKalman(opts ...kalmanOption) *kalman {
	k := &kalman{
		gain:                                 0,     // 初始增益为0
		estimate:                             0,     // 初始估计为0
		processUncertainty:                   1e-3,  // 很小的过程不确定性
		estimateError:                        0.1,   // 初始估计误差
		measurementUncertainty:               0,     // 初始测量不确定性（会动态更新）
		disableMeasurementUncertaintyUpdates: false, // 默认启用动态更新
	}

	// 应用选项
	for _, opt := range opts {
		opt(k)
	}

	return k
}

// updateEstimate 更新卡尔曼滤波器的估计值
// 这是卡尔曼滤波器的核心预测-更新循环
func (k *kalman) updateEstimate(measurement time.Duration) time.Duration {
	// 计算当前和上一次的延时的差值
	// 正残差表示测量值高于估计值，负残差表示测量值低于估计值
	z := measurement - k.estimate

	// 转换为毫秒，便于计算
	zms := float64(z.Microseconds()) / 1000.0

	// 动态更新测量不确定性
	// 这使得滤波器能够适应不同的网络条件
	if !k.disableMeasurementUncertaintyUpdates {
		// 计算alpha因子，用于指数加权移动平均
		// 基于包间隔(假设30ms包间隔，5ms分组间隔)
		//R_new = alpha * R_old + (1 - alpha) * 新观测   // 每 30ms 一次有效测量（一帧），但分组是每 5ms ，就是避免波动太大
		alpha := math.Pow((1 - chi), 30.0/(1000.0*5*float64(time.Millisecond)))
		// k.measurementUncertainty（R）：测量噪声方差（我们对测量的信任程度）
		// k.estimateError（P）：当前估计的不确定性（方差）
		// k.gain（K）：卡尔曼增益，决定“信测量多还是信模型多”
		// 计算当前不确定性的平方根 3σ 是统计学中的异常阈值：在高斯分布中，99.7% 的数据落在 ±3σ 内
		root := math.Sqrt(k.measurementUncertainty)
		root3 := 3 * root

		if zms > root3 {
			// 如果残差很大（超过3倍标准差），说明可能有突发拥塞
			//为了避免 R 瞬间爆炸（导致滤波器“失灵”），用 root3² 代替 zms² 进行保守更新。
			k.measurementUncertainty = math.Max(alpha*k.measurementUncertainty+(1-alpha)*root3*root3, 1)
		} else {
			// 残差在正常范围内 → 用真实误差平方 zms² 更新 R，使其反映当前噪声水平。
			// math.Max(..., 1)：防止 R 趋近于 0（否则增益=1，完全相信测量，失去滤波作用）。
			k.measurementUncertainty = math.Max(alpha*k.measurementUncertainty+(1-alpha)*zms*zms, 1)
		}
	}

	// 预测步骤：计算先验估计不确定性
	// 作用：预测当前时刻的先验估计误差方差（P⁻）。
	// 原理：
	// 上一时刻的后验不确定性是 k.estimateError（P⁺）。
	// 由于系统会随时间演化（网络延迟可能自然变化），加入过程噪声 k.processUncertainty（Q）。
	estimateUncertainty := k.estimateError + k.processUncertainty

	// 计算卡尔曼增益
	// 作用：计算卡尔曼增益 K，决定新测量对估计的影响权重。
	// 理解：
	// 如果 R（测量噪声）很大 → 分母大 → K 小 → 更信模型预测（平滑，抗噪）
	// 如果 R 很小 → K 接近 1 → 更信测量（响应快）
	// 如果 P⁻（预测不确定性）大 → K 大 → 更愿意相信新测量来修正
	k.gain = estimateUncertainty / (estimateUncertainty + k.measurementUncertainty)

	// 更新步骤：使用卡尔曼增益更新估计值
	// 新估计 = 旧估计 + 增益 × 残差
	k.estimate += time.Duration(k.gain * zms * float64(time.Millisecond))

	// 更新后验估计不确定性
	// 新的不确定性 = (1 - 增益) × 先验不确定性
	// 这确保了不确定性始终在减少（因为融合了新的测量信息）
	k.estimateError = (1 - k.gain) * estimateUncertainty

	return k.estimate
}
