// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

import (
	"math"
	"sync"
	"time"

	"github.com/pion/interceptor/internal/cc"
	"github.com/pion/logging"
)

const (
	// 常量来源:
	// https://datatracker.ietf.org/doc/html/draft-ietf-rmcat-gcc-02#section-6

	increaseLossThreshold = 0.02              // 增加比特率的丢包阈值 (2%)
	increaseTimeThreshold = 200 * time.Millisecond // 增加比特率的最小时间间隔
	increaseFactor        = 1.05               // 增加比特率的倍数 (5%)

	decreaseLossThreshold = 0.1               // 降低比特率的丢包阈值 (10%)
	decreaseTimeThreshold = 200 * time.Millisecond // 降低比特率的最小时间间隔
)

// LossStats 包含基于丢包率控制器的内部统计信息
type LossStats struct {
	TargetBitrate int     // 目标比特率
	AverageLoss   float64 // 平均丢包率
}

// lossBasedBandwidthEstimator 基于丢包率的带宽估计器
type lossBasedBandwidthEstimator struct {
	lock           sync.Mutex          // 互斥锁
	maxBitrate     int                 // 最大比特率
	minBitrate     int                 // 最小比特率
	bitrate        int                 // 当前比特率
	averageLoss    float64             // 平均丢包率
	lastLossUpdate time.Time           // 上次丢包更新时间
	lastIncrease   time.Time           // 上次增加比特率时间
	lastDecrease   time.Time           // 上次降低比特率时间
	log            logging.LeveledLogger // 日志记录器
}

// newLossBasedBWE 创建一个新的基于丢包率的带宽估计器
func newLossBasedBWE(initialBitrate int) *lossBasedBandwidthEstimator {
	return &lossBasedBandwidthEstimator{
		lock:           sync.Mutex{},                                                   // 初始化互斥锁
		maxBitrate:     100_000_000,                                                    // 最大比特率 100 Mbps
		minBitrate:     100_000,                                                         // 最小比特率 100 kbps
		bitrate:        initialBitrate,                                                  // 初始比特率
		averageLoss:    0,                                                               // 初始平均丢包率
		lastLossUpdate: time.Time{},                                                     // 初始化时间
		lastIncrease:   time.Time{},                                                     // 初始化时间
		lastDecrease:   time.Time{},                                                     // 初始化时间
		log:            logging.NewDefaultLoggerFactory().NewLogger("gcc_loss_controller"), // 创建日志记录器
	}
}

// getEstimate 获取当前的带宽估计
func (e *lossBasedBandwidthEstimator) getEstimate(wantedRate int) LossStats {
	e.lock.Lock()
	defer e.lock.Unlock()

	// 如果当前比特率未初始化，使用期望速率初始化
	if e.bitrate <= 0 {
		e.bitrate = clampInt(wantedRate, e.minBitrate, e.maxBitrate)
	}

	// 确保不超过请求的速率
	e.bitrate = min(wantedRate, e.bitrate)

	return LossStats{
		TargetBitrate: e.bitrate,    // 返回目标比特率
		AverageLoss:   e.averageLoss, // 返回平均丢包率
	}
}

// updateLossEstimate 根据反馈更新丢包估计和比特率
func (e *lossBasedBandwidthEstimator) updateLossEstimate(results []cc.Acknowledgment) {
	if len(results) == 0 {
		return
	}

	// 统计丢包数量（Arrival为零表示包未到达）
	packetsLost := 0
	for _, p := range results {
		if p.Arrival.IsZero() {
			packetsLost++
		}
	}

	e.lock.Lock()
	defer e.lock.Unlock()

	// 计算当前丢包率
	lossRatio := float64(packetsLost) / float64(len(results))

	// 更新平均丢包率（使用指数加权移动平均）
	e.averageLoss = e.average(time.Since(e.lastLossUpdate), e.averageLoss, lossRatio)
	e.lastLossUpdate = time.Now()

	// 计算用于增加和降低比特率的丢包率
	// increaseLoss取较大值，更保守
	increaseLoss := math.Max(e.averageLoss, lossRatio)
	// decreaseLoss取较小值，更激进
	decreaseLoss := math.Min(e.averageLoss, lossRatio)

	// 增加比特率的条件：丢包率低且距离上次增加足够久
	if increaseLoss < increaseLossThreshold && time.Since(e.lastIncrease) > increaseTimeThreshold {
		e.log.Infof(
			"loss controller increasing; averageLoss: %v, decreaseLoss: %v, increaseLoss: %v",
			e.averageLoss, decreaseLoss, increaseLoss,
		)
		e.lastIncrease = time.Now()
		// 增加5%比特率
		e.bitrate = clampInt(int(increaseFactor*float64(e.bitrate)), e.minBitrate, e.maxBitrate)
	} else if decreaseLoss > decreaseLossThreshold && time.Since(e.lastDecrease) > decreaseTimeThreshold {
		// 降低比特率的条件：丢包率高且距离上次降低足够久
		e.log.Infof(
			"loss controller decreasing; averageLoss: %v, decreaseLoss: %v, increaseLoss: %v",
			e.averageLoss, decreaseLoss, increaseLoss,
		)
		e.lastDecrease = time.Now()
		// 降低比特率，降低幅度与丢包率成正比
		e.bitrate = clampInt(int(float64(e.bitrate)*(1-0.5*decreaseLoss)), e.minBitrate, e.maxBitrate)
	}
}

// average 计算指数加权移动平均
// delta: 距离上次更新的时间
// prev: 上次的平均值
// sample: 新的样本值
func (e *lossBasedBandwidthEstimator) average(delta time.Duration, prev, sample float64) float64 {
	// 时间常数200ms，时间越长，历史值影响越小
	return sample + math.Exp(-float64(delta.Milliseconds())/200.0)*(prev-sample)
}
