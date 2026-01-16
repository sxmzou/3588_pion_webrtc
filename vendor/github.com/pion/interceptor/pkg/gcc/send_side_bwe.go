// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

//   WebRTC 拥塞控制步骤详解

//   第一步：发送端初始化

//   1. 创建 SendSideBWE：
//     - 设置初始比特率（默认 10 kbps）
//     - 设置最小/最大比特率限制（5 kbps - 50 Mbps）
//     - 初始化延迟控制器和丢包控制器
//     - 创建反馈适配器
//   2. 添加媒体流（AddStream）：
//     - 检查是否支持 TWCC 扩展
//     - 包装 RTP Writer，在发送前记录包信息
//     - 将流添加到 Pacer 进行平滑发送

//   第二步：数据包发送

//   1. 记录发送信息：
//   feedbackAdapter.OnSent(time.Now(), header, len(payload), attributes)
//     - 记录包的序列号、大小、发送时间
//     - 对于 TWCC，提取传输序列号
//   2. 平滑发送（Pacer）：
//     - 使用漏桶算法控制发送节奏
//     - 允许短暂突发（超出目标速率 50%）
//     - 5ms 间隔的滴答发送

//   第三步：接收端反馈生成

//   1. TWCC 反馈生成（在接收端）：
//     - 收集每个包的接收时间
//     - 计算包间延迟变化
//     - 定期发送 TransportLayerCC 反馈包
//   2. 反馈格式：
//     - Base Sequence Number：基础序列号
//     - Reference Time：参考时间
//     - Packet Chunks：包状态块（运行长度或状态向量编码）
//     - Receive Deltas：接收时间差列表

//   第四步：发送端反馈处理

//   1. 解析反馈（WriteRTCP）：
//   switch fb := pkt.(type) {
//   case *rtcp.TransportLayerCC:
//       acks = e.feedbackAdapter.OnTransportCCFeedback(now, fb)
//   case *rtcp.CCFeedbackReport:
//       acks = e.feedbackAdapter.OnRFC8888Feedback(now, fb)
//   }
//   2. 计算 RTT：
//   // RTT = (当前时间 - 发送时间) - (反馈发送时间 - 接收时间)
//   rtt := now.Sub(ack.Departure) - pendingTime
//     - 这个 RTT 比 SR/RR 计算的更精确
//     - 使用每个包的精确时间戳

//   第五步：延迟控制器处理

//   1. 包分组处理：
//     - 将 5ms 内的包分组
//     - 计算组的发送和接收时间
//     - 减少噪声影响
//   2. 趋势估计（slope_estimator.go）：
//   // 计算组间延迟变化 (IGDV)
//   IGDV = arrival_time_diff - departure_time_diff
//     - 计算延迟梯度（趋势线）
//     - 使用卡尔曼滤波平滑结果
//   3. 过载检测（overuse_detector.go）：
//     - 比较延迟梯度与自适应阈值
//     - 使用滞后机制避免抖动
//     - 确定网络状态：过载/正常/利用率低
//   4. 速率调整（rate_controller.go）：
//     - 增加：指数增长 1.08^t（每秒 8%）
//     - 减少：乘法减少 ×0.85（减少 15%）
//     - 限制在合理范围内

//   第六步：丢包控制器处理

//   1. 统计丢包率：
//   lossRatio = packetsLost / totalPackets
//   2. 平滑处理：
//     - 使用 EWMA（200ms 时间常数）
//     - 避免短期波动影响
//   3. 速率调整：
//     - 增长条件：丢包率 < 2% → 增加 5%
//     - 降低条件：丢包率 > 10% → 减少 (1 - 0.5×lossRatio)
//     - 最小调整间隔 200ms

//   第七步：最终决策

//   1. 合并结果（onDelayUpdate）：
//   // 取两者最小值，确保网络稳定
//   finalBitrate = min(delayBitrate, lossBitrate)
//   2. 更新 Pacer：
//     - 设置新的目标比特率
//     - 触发回调通知应用

//   第八步：持续循环

//   1. 实时反馈循环：
//     - 发送包 → 接收端反馈 → 处理反馈 → 调整速率
//     - 每 20-50ms 一个反馈周期
//   2. 自适应调整：
//     - 自适应阈值根据网络状况调整
//     - 延迟控制器动态调整检测敏感度
//  | 算法功能        | Pion WebRTC (当前实现)             | Google WebRTC (标准实现) | 差异说明         |
//   |-------------|--------------------------------|----------------------|--------------|
//   | 包组时间差计算     | ✅ 简单实现interGroupDelayVariation | ✅ 完整实现               | 两者都有，Pion更简洁 |
//   | 线性回归最小二乘法   | ❌ 未实现                          | ✅ 使用最小二乘法拟合延迟趋势      | Pion改用一阶差分   |
//   | Trend网络过载检测 | ❌ 未实现                          | ✅ 基于统计的过载检测          | Pion改用简单计数器  |
//   | 贝叶斯吞吐量ALR检测 | ❌ 未实现                          | ✅ 贝叶斯分类器             | Pion改用固定规则   |
//   | Probe码率     | ❌ 未实现                          | ✅ 周期性探测              | Pion仅用AIMD探测 |
//   | 延迟滤波        | ✅ 卡尔曼滤波                        | ✅ 卡尔曼滤波              | 实现方式相似       |
//   | AIMD策略      | ✅ 简单实现                         | ✅ 完整实现               | Pion版本更简单    |
//   | 自适应阈值       | ✅ 快增慢减                         | ✅ 快增慢减               | 两者都有         |
//   | 过载检测        | ✅ 时间滞后机制                       | ✅ 时间滞后机制             | 实现方式相似       |

import (
	"errors"
	"math"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/internal/cc"
	"github.com/pion/interceptor/internal/ntp"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

const (
	transportCCURI = "http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01" // TWCC扩展URI
	latestBitrate  = 10_000                                                                      // 默认初始比特率 (10 kbps)
	minBitrate     = 5_000                                                                       // 最小比特率 (5 kbps)
	maxBitrate     = 50_000_000                                                                  // 最大比特率 (50 Mbps)
)

// ErrSendSideBWEClosed 当SendSideBWE关闭后调用WriteRTCP时返回此错误
var ErrSendSideBWEClosed = errors.New("SendSideBwe closed")

// Pacer 是数据包平滑发送器的接口
type Pacer interface {
	interceptor.RTPWriter
	AddStream(ssrc uint32, writer interceptor.RTPWriter) // 添加流
	SetTargetBitrate(int)                                // 设置目标比特率
	Close() error                                        // 关闭
}

// Stats 包含带宽估计器的内部统计信息
type Stats struct {
	LossStats  // 丢包统计信息
	DelayStats // 延迟统计信息
}

// SendSideBWE 实现了基于丢包和延迟的GCC（Google拥塞控制）
type SendSideBWE struct {
	pacer           Pacer                        // 数据包平滑发送器
	lossController  *lossBasedBandwidthEstimator // 基于丢包的带宽估计器
	delayController *delayController             // 延迟控制器
	feedbackAdapter *cc.FeedbackAdapter          // 反馈适配器

	onTargetBitrateChange func(bitrate int) // 目标比特率变化回调

	lock          sync.Mutex // 互斥锁
	latestStats   Stats      // 最新统计信息
	latestBitrate int        // 最新比特率
	minBitrate    int        // 最小比特率
	maxBitrate    int        // 最大比特率

	close     chan struct{} // 关闭信号通道
	closeLock sync.RWMutex  // 关闭锁
}

// Option 用于配置带宽估计器
type Option func(*SendSideBWE) error

// SendSideBWEInitialBitrate 设置新GCC拦截器的初始比特率
func SendSideBWEInitialBitrate(rate int) Option {
	return func(e *SendSideBWE) error {
		e.latestBitrate = rate
		return nil
	}
}

// SendSideBWEMaxBitrate 设置新GCC拦截器的最大比特率
func SendSideBWEMaxBitrate(rate int) Option {
	return func(e *SendSideBWE) error {
		e.maxBitrate = rate
		return nil
	}
}

// SendSideBWEMinBitrate 设置新GCC拦截器的最小比特率
func SendSideBWEMinBitrate(rate int) Option {
	return func(e *SendSideBWE) error {
		e.minBitrate = rate
		return nil
	}
}

// SendSideBWEPacer 设置要使用的平滑发送算法
func SendSideBWEPacer(p Pacer) Option {
	return func(e *SendSideBWE) error {
		e.pacer = p
		return nil
	}
}

// 1.NewSendSideBWE 创建一个新的发送端带宽估计器
func NewSendSideBWE(opts ...Option) (*SendSideBWE, error) {
	// 初始化SendSideBWE结构体
	send := &SendSideBWE{
		pacer:                 nil,                     // 稍后设置
		lossController:        nil,                     // 稍后设置
		delayController:       nil,                     // 稍后设置
		feedbackAdapter:       cc.NewFeedbackAdapter(), // 创建反馈适配器
		onTargetBitrateChange: nil,                     // 初始无回调
		lock:                  sync.Mutex{},            // 初始化互斥锁
		latestStats:           Stats{},                 // 初始统计信息为空
		latestBitrate:         latestBitrate,           // 使用默认初始比特率
		minBitrate:            minBitrate,              // 使用默认最小比特率
		maxBitrate:            maxBitrate,              // 使用默认最大比特率
		close:                 make(chan struct{}),     // 创建关闭通道
	}

	// 应用所有选项
	for _, opt := range opts {
		if err := opt(send); err != nil {
			return nil, err
		}
	}

	// 如果没有设置pacer，使用默认的漏桶pacer
	if send.pacer == nil {
		send.pacer = NewLeakyBucketPacer(send.latestBitrate)
	}

	// 创建基于丢包的带宽估计器
	send.lossController = newLossBasedBWE(send.latestBitrate)

	// 创建延迟控制器
	send.delayController = newDelayController(delayControllerConfig{
		nowFn:          time.Now,           // 使用系统时间
		initialBitrate: send.latestBitrate, // 初始比特率
		minBitrate:     send.minBitrate,    // 最小比特率
		maxBitrate:     send.maxBitrate,    // 最大比特率
	})

	// 设置延迟更新回调
	send.delayController.onUpdate(send.onDelayUpdate)

	return send, nil
}

// 1.AddStream 向带宽估计器添加一个新的流
func (e *SendSideBWE) AddStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	var hdrExtID uint8

	// 查找TWCC扩展的ID
	for _, e := range info.RTPHeaderExtensions {
		if e.URI == transportCCURI {
			hdrExtID = uint8(e.ID) //nolint:gosec // G115
			break
		}
	}

	// 将流添加到pacer，并包装RTPWriter以记录发送信息
	e.pacer.AddStream(info.SSRC, interceptor.RTPWriterFunc(
		func(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
			// 如果有TWCC扩展ID，将其添加到属性中
			if hdrExtID != 0 {
				if attributes == nil {
					attributes = make(interceptor.Attributes)
				}
				// 设置TWCC扩展ID，供feedbackAdapter使用
				attributes.Set(cc.TwccExtensionAttributesKey, hdrExtID)
			}

			//  第二步：数据包发送 记录包的发送信息，用于后续反馈处理
			if err := e.feedbackAdapter.OnSent(time.Now(), header, len(payload), attributes); err != nil {
				return 0, err
			}

			// 实际发送包
			return writer.Write(header, payload, attributes)
		},
	))

	// 返回pacer作为新的RTPWriter
	return e.pacer
}

// WriteRTCP 将RTCP反馈添加到带宽估计器进行处理
//
//nolint:cyclop
func (e *SendSideBWE) WriteRTCP(pkts []rtcp.Packet, _ interceptor.Attributes) error {
	now := time.Now()
	e.closeLock.RLock()
	defer e.closeLock.RUnlock()

	// 检查是否已关闭
	if e.isClosed() {
		return ErrSendSideBWEClosed
	}

	// 处理每个RTCP包
	for _, pkt := range pkts {
		var acks []cc.Acknowledgment
		var err error
		var feedbackSentTime time.Time

		// 根据不同的反馈类型处理
		switch fb := pkt.(type) {
		case *rtcp.TransportLayerCC:
			// 处理TWCC反馈
			acks, err = e.feedbackAdapter.OnTransportCCFeedback(now, fb)
			if err != nil {
				return err
			}
			// 获取最新的反馈发送时间
			for i, ack := range acks {
				if i == 0 {
					feedbackSentTime = ack.Arrival
					continue
				}
				if ack.Arrival.After(feedbackSentTime) {
					feedbackSentTime = ack.Arrival
				}
			}
		case *rtcp.CCFeedbackReport:
			// 处理RFC8888反馈
			acks = e.feedbackAdapter.OnRFC8888Feedback(now, fb)
			feedbackSentTime = ntp.ToTime(uint64(fb.ReportTimestamp) << 16)
		default:
			// 忽略其他类型的RTCP包
			continue
		}

		// 计算最小RTT
		feedbackMinRTT := time.Duration(math.MaxInt)
		for _, ack := range acks {
			if ack.Arrival.IsZero() {
				continue
			}
			// 计算：RTT = (当前时间 - 发送时间) - (反馈发送时间 - 接收时间) 他和SR和RR包算出来的rtt不一样,数据来源并不一样,精度相比于SR/RR包会高一些
			pendingTime := feedbackSentTime.Sub(ack.Arrival)
			rtt := now.Sub(ack.Departure) - pendingTime
			feedbackMinRTT = time.Duration(min(int(rtt), int(feedbackMinRTT)))
		}

		// 更新RTT估计
		if feedbackMinRTT < math.MaxInt {
			e.delayController.updateRTT(feedbackMinRTT)
		}

		// 更新丢包估计
		e.lossController.updateLossEstimate(acks)
		// 更新延迟估计
		e.delayController.updateDelayEstimate(acks)
	}

	return nil
}

// GetTargetBitrate 返回当前目标比特率（比特/秒）
func (e *SendSideBWE) GetTargetBitrate() int {
	e.lock.Lock()
	defer e.lock.Unlock()

	return e.latestBitrate
}

// GetStats 返回带宽估计器的内部统计信息
func (e *SendSideBWE) GetStats() map[string]any {
	e.lock.Lock()
	defer e.lock.Unlock()

	return map[string]any{
		"lossTargetBitrate":  e.latestStats.LossStats.TargetBitrate,                      // 基于丢包的目标比特率
		"averageLoss":        e.latestStats.AverageLoss,                                  // 平均丢包率
		"delayTargetBitrate": e.latestStats.DelayStats.TargetBitrate,                     // 基于延迟的目标比特率
		"delayMeasurement":   float64(e.latestStats.Measurement.Microseconds()) / 1000.0, // 延迟测量值（毫秒）
		"delayEstimate":      float64(e.latestStats.Estimate.Microseconds()) / 1000.0,    // 延迟估计值（毫秒）
		"delayThreshold":     float64(e.latestStats.Threshold.Microseconds()) / 1000.0,   // 延迟阈值（毫秒）
		"usage":              e.latestStats.Usage.String(),                               // 带宽使用状态
		"state":              e.latestStats.State.String(),                               // 延迟控制状态
	}
}

// OnTargetBitrateChange 设置当目标比特率变化时的回调函数
func (e *SendSideBWE) OnTargetBitrateChange(f func(bitrate int)) {
	e.onTargetBitrateChange = f
}

// isClosed 检查SendSideBWE是否已关闭
func (e *SendSideBWE) isClosed() bool {
	select {
	case <-e.close:
		return true
	default:
		return false
	}
}

// Close 停止并关闭带宽估计器
func (e *SendSideBWE) Close() error {
	e.closeLock.Lock()
	defer e.closeLock.Unlock()

	// 关闭延迟控制器
	if err := e.delayController.Close(); err != nil {
		return err
	}
	// 关闭通道
	close(e.close)

	// 关闭pacer
	return e.pacer.Close()
}

// onDelayUpdate 处理延迟更新回调 处理rate_controller.go  中onDelayStats回来的数据，回来的是aimd调整过的码率
func (e *SendSideBWE) onDelayUpdate(delayStats DelayStats) {
	e.lock.Lock()
	defer e.lock.Unlock()

	// 获取基于丢包的估计
	lossStats := e.lossController.getEstimate(delayStats.TargetBitrate)

	bitrateChanged := false
	// 取延迟和丢包估计的较小值作为最终比特率，并确保不低于最小码率
	bitrate := max(min(delayStats.TargetBitrate, lossStats.TargetBitrate), e.minBitrate)
	if bitrate != e.latestBitrate {
		bitrateChanged = true
		e.latestBitrate = bitrate
		// 更新pacer的目标比特率
		e.pacer.SetTargetBitrate(e.latestBitrate)
	}

	// 如果比特率发生变化，调用回调函数
	if bitrateChanged && e.onTargetBitrateChange != nil {
		go e.onTargetBitrateChange(bitrate)
	}

	// 更新统计信息
	e.latestStats = Stats{
		LossStats:  lossStats,
		DelayStats: delayStats,
	}
}
