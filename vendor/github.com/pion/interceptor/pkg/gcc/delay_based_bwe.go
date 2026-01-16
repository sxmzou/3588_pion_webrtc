// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

// 基于延迟的拥塞控制实现
// 该模块通过分析数据包的延迟变化来检测网络拥塞，并动态调整发送速率

import (
	"sync"
	"time"

	"github.com/pion/interceptor/internal/cc"
	"github.com/pion/logging"
)

// DelayStats 包含基于延迟的拥塞控制器的内部统计信息
type DelayStats struct {
	Measurement      time.Duration // 延迟测量值（基于包间延迟变化计算）
	Estimate         time.Duration // 延迟估计值（经过滤波处理）
	Threshold        time.Duration // 延迟阈值（用于判断是否过载）
	LastReceiveDelta time.Duration // 最后一次接收时间差

	Usage         usage // 带宽使用状态（正常/过载/利用率低）
	State         state // 延迟控制状态（保持/增加/减少）
	TargetBitrate int   // 目标比特率（bps）
}

// now 函数类型，用于获取当前时间
type now func() time.Time

// delayController 基于延迟的拥塞控制器
// 它通过分析包间延迟变化来检测网络拥塞
type delayController struct {
	ackPipe     chan<- []cc.Acknowledgment // 用于传输ACK确认信息的管道
	ackRatePipe chan<- []cc.Acknowledgment // 用于计算ACK接收速率的管道

	*arrivalGroupAccumulator // 到达组累加器，负责将接收到的包分组
	*rateController          // 速率控制器，根据延迟状态调整发送速率

	onUpdateCallback func(DelayStats) // 延迟统计更新时的回调函数

	wg sync.WaitGroup // 等待组，用于管理goroutine的生命周期

	log logging.LeveledLogger // 日志记录器
}

// delayControllerConfig 延迟控制器的配置参数
type delayControllerConfig struct {
	nowFn          now // 获取当前时间的函数
	initialBitrate int // 初始比特率（bps）
	minBitrate     int // 最小比特率（bps）
	maxBitrate     int // 最大比特率（bps）
}

// newDelayController 创建一个新的延迟控制器
// 它会启动两个goroutine：
// 1. 一个处理到达组累加，计算延迟梯度
// 2. 一个计算接收速率，用于速率控制
func newDelayController(delayConfig delayControllerConfig) *delayController {
	// 创建用于传输ACK信息的通道
	ackPipe := make(chan []cc.Acknowledgment)
	ackRatePipe := make(chan []cc.Acknowledgment)

	// 初始化延迟控制器
	delayController := &delayController{
		ackPipe:                 ackPipe,
		ackRatePipe:             ackRatePipe,
		arrivalGroupAccumulator: nil, // 稍后设置
		rateController:          nil, // 稍后设置
		onUpdateCallback:        nil,
		wg:                      sync.WaitGroup{},
		log:                     logging.NewDefaultLoggerFactory().NewLogger("gcc_delay_controller"),
	}

	// 创建速率控制器，负责根据延迟统计调整目标比特率
	rateController := newRateController(
		delayConfig.nowFn, delayConfig.initialBitrate, delayConfig.minBitrate, delayConfig.maxBitrate,
		func(ds DelayStats) {
			// 当延迟统计更新时，记录日志并调用回调函数
			delayController.log.Infof("delaystats: %v", ds)
			if delayController.onUpdateCallback != nil {
				delayController.onUpdateCallback(ds)
			}
		},
	)
	delayController.rateController = rateController

	// 创建过载检测器，使用自适应阈值来检测网络过载
	// 参数：自适应阈值、超时时间(10ms)、速率控制器的回调函数
	overuseDetector := newOveruseDetector(newAdaptiveThreshold(), 10*time.Millisecond, rateController.onDelayStats)

	// 创建斜率估计器，使用卡尔曼滤波器来估计延迟趋势
	// 参数：卡尔曼滤波器、过载检测器的回调函数
	slopeEstimator := newSlopeEstimator(newKalman(), overuseDetector.onDelayStats)

	// 创建到达组累加器，负责将包分组以便计算延迟
	arrivalGroupAccumulator := newArrivalGroupAccumulator()

	// 创建速率计算器，用于计算吞吐量
	// 参数：窗口大小(500ms)
	rc := newRateCalculator(500 * time.Millisecond)

	// 启动两个goroutine处理延迟和速率计算
	delayController.wg.Add(2)

	// 第一个goroutine：处理到达组累加
	go func() {
		defer delayController.wg.Done()
		// 从ackPipe读取ACK，将包分组后传递给斜率估计器
		arrivalGroupAccumulator.run(ackPipe, slopeEstimator.onArrivalGroup)
	}()

	// 第二个goroutine：计算接收速率
	go func() {
		defer delayController.wg.Done()
		// 从ackRatePipe读取ACK，计算速率后传递给速率控制器
		rc.run(ackRatePipe, rateController.onReceivedRate)
	}()

	return delayController
}

// onUpdate 设置延迟统计更新时的回调函数
func (d *delayController) onUpdate(f func(DelayStats)) {
	d.onUpdateCallback = f
}

// updateDelayEstimate 更新延迟估计
// 当收到新的ACK确认信息时调用此方法
func (d *delayController) updateDelayEstimate(acks []cc.Acknowledgment) {
	// 将ACK信息发送到两个处理管道：
	// 1. ackPipe - 用于延迟分析（包分组、斜率估计、过载检测）
	// 2. ackRatePipe - 用于计算接收速率
	d.ackPipe <- acks
	d.ackRatePipe <- acks
}

// Close 关闭延迟控制器
// 会关闭所有通道并等待所有goroutine退出
func (d *delayController) Close() error {
	// 等待所有goroutine完成后才返回
	defer d.wg.Wait()

	// 关闭通道，通知goroutine退出
	close(d.ackPipe)
	close(d.ackRatePipe)

	return nil
}
