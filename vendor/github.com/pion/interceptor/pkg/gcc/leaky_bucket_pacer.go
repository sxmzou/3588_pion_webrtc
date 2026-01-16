// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package gcc

// 漏桶平滑发送器实现
// 该模块实现漏桶算法，平滑发送数据包，避免网络突发流量
// 这是WebRTC拥塞控制的重要组成部分

import (
	"container/list"
	"errors"
	"sync"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/logging"
	"github.com/pion/rtp"
)

// 漏桶Pacer池类型转换失败错误
var errLeakyBucketPacerPoolCastFailed = errors.New("failed to access leaky bucket pacer pool, cast failed")

// item 表示队列中的数据包项
type item struct {
	header     *rtp.Header            // RTP头部
	payload    *[]byte                // 负载数据（从池中获取）
	size       int                    // 负载大小
	attributes interceptor.Attributes // 包属性
}

// LeakyBucketPacer 漏桶平滑发送器
// 实现漏桶算法，以恒定速率发送数据包，避免网络拥塞
type LeakyBucketPacer struct {
	log logging.LeveledLogger // 日志记录器

	f                 float64    // 突发因子（1.5），允许短暂超出目标速率
	targetBitrate     int        // 目标比特率（bps）
	targetBitrateLock sync.Mutex // 目标比特率锁

	pacingInterval time.Duration // 发送间隔（5ms）

	qLock sync.RWMutex  // 队列锁
	queue *list.List    // 数据包队列
	done  chan struct{} // 关闭信号通道

	ssrcToWriter map[uint32]interceptor.RTPWriter // SSRC到写入器的映射
	writerLock   sync.RWMutex                     // 写入器映射锁

	pool *sync.Pool // 对象池，用于复用字节切片
}

// NewLeakyBucketPacer 初始化一个新的漏桶平滑发送器
// 参数initialBitrate：初始目标比特率（bps）
func NewLeakyBucketPacer(initialBitrate int) *LeakyBucketPacer {
	pacer := &LeakyBucketPacer{
		log:            logging.NewDefaultLoggerFactory().NewLogger("pacer"),
		f:              1.5,                                // 允许超出目标速率50%
		targetBitrate:  initialBitrate,                     // 初始目标比特率
		pacingInterval: 5 * time.Millisecond,               // 每5ms检查一次队列
		qLock:          sync.RWMutex{},                     // 队列读写锁
		queue:          list.New(),                         // 创建空队列
		done:           make(chan struct{}),                // 关闭信号通道
		ssrcToWriter:   map[uint32]interceptor.RTPWriter{}, // SSRC映射
		pool:           &sync.Pool{},                       // 对象池
	}

	// 初始化对象池，用于复用1460字节的数据缓冲区
	// 1460是典型的以太网MTU减去IP和UDP头部
	pacer.pool = &sync.Pool{
		New: func() any {
			b := make([]byte, 1460)
			return &b
		},
	}

	// 启动发送器的主循环
	go pacer.Run()

	return pacer
}

// AddStream 向Pacer添加新的流及其对应的写入器
// 参数ssrc：流的同步源标识符
// 参数writer：该流的RTP包写入器
func (p *LeakyBucketPacer) AddStream(ssrc uint32, writer interceptor.RTPWriter) {
	p.writerLock.Lock()
	defer p.writerLock.Unlock()
	p.ssrcToWriter[ssrc] = writer
}

// SetTargetBitrate 更新Pacer允许发送的目标比特率
// Pacer可能会超出此限制的p.f倍（默认1.5倍）
// 参数rate：新的目标比特率（bps）
func (p *LeakyBucketPacer) SetTargetBitrate(rate int) {
	p.targetBitrateLock.Lock()
	defer p.targetBitrateLock.Unlock()
	// 乘以突发因子，允许短暂超出目标速率
	p.targetBitrate = int(p.f * float64(rate))
}

// getTargetBitrate 获取当前目标比特率（内部使用）
func (p *LeakyBucketPacer) getTargetBitrate() int {
	p.targetBitrateLock.Lock()
	defer p.targetBitrateLock.Unlock()

	return p.targetBitrate
}

// Write 发送数据包到之前注册的流
// 该方法不会立即发送，而是将包加入发送队列
// 参数header：RTP头部
// 参数payload：负载数据
// 参数attributes：包属性
// 返回值：发送的字节数和错误
func (p *LeakyBucketPacer) Write(header *rtp.Header, payload []byte, attributes interceptor.Attributes) (int, error) {
	// 从对象池获取缓冲区
	buf, ok := p.pool.Get().(*[]byte)
	if !ok {
		return 0, errLeakyBucketPacerPoolCastFailed
	}

	// 复制负载数据到缓冲区
	copy(*buf, payload)
	// 克隆RTP头部
	hdr := header.Clone()

	// 将包加入发送队列
	p.qLock.Lock()
	p.queue.PushBack(&item{
		header:     &hdr,
		payload:    buf,
		size:       len(payload),
		attributes: attributes,
	})
	p.qLock.Unlock()

	// 返回包的大小（头部+负载）
	return header.MarshalSize() + len(payload), nil
}

// Run 启动漏桶平滑发送器的主循环
// 该方法以固定间隔检查发送队列，按照目标比特率发送数据包
func (p *LeakyBucketPacer) Run() {
	// 创建定时器，按照pacingInterval（5ms）间隔触发
	ticker := time.NewTicker(p.pacingInterval)
	defer ticker.Stop()

	// 记录上次发送时间
	lastSent := time.Now()

	// 主循环
	for {
		select {
		case <-p.done:
			// 收到关闭信号，退出
			return
		case now := <-ticker.C:
			// 	now.Sub(lastSent).Milliseconds() → 自上次发送以来经过的毫秒数（Δt）
			// p.getTargetBitrate() → 当前允许的最大比特率（bps）
			// 总可发送比特数 = Δt (ms) × bitrate (bps) ÷ 1000 (ms/s)
			// = Δt × bitrate / 1000 （单位：bit）
			// 转为字节数：再 ÷ 8 → Δt × bitrate / 8000
			// ✅ 所以 budget 表示：在当前码率限制下，这段时间最多能发多少字节。
			// 8000 = 1000毫秒/秒 * 8比特/字节 ，gcc算法就是在这一步发挥作用，通过预估的码率算出budget大小
			budget := int(float64(now.Sub(lastSent).Milliseconds()) * float64(p.getTargetBitrate()) / 8000.0)

			// 获取队列锁
			p.qLock.Lock()
			// 在有包且有预算时发送
			for p.queue.Len() != 0 && budget > 0 {
				p.log.Infof("budget=%v, len(queue)=%v, targetBitrate=%v", budget, p.queue.Len(), p.getTargetBitrate())

				// 从队列头部取出一个包
				next, ok := p.queue.Remove(p.queue.Front()).(*item)
				p.qLock.Unlock()

				if !ok {
					p.log.Warnf("failed to access leaky bucket pacer queue, cast failed")
					p.qLock.Lock()
					continue
				}

				// 查找对应的写入器
				p.writerLock.RLock()
				writer, ok := p.ssrcToWriter[next.header.SSRC]
				p.writerLock.RUnlock()

				if !ok {
					// 没有找到写入器，释放资源并继续
					p.log.Warnf("no writer found for ssrc: %v", next.header.SSRC)
					p.pool.Put(next.payload)
					p.qLock.Lock()
					continue
				}

				// 实际发送数据包，只处理rtp
				n, err := writer.Write(next.header, (*next.payload)[:next.size], next.attributes)
				if err != nil {
					p.log.Errorf("failed to write packet: %v", err)
				}

				// 更新状态
				lastSent = now
				budget -= n // 减少预算

				// 将缓冲区返回对象池
				p.pool.Put(next.payload)
				p.qLock.Lock()
			}
			p.qLock.Unlock()
		}
	}
}

// Close 关闭漏桶平滑发送器
// 会发送关闭信号，停止主循环
func (p *LeakyBucketPacer) Close() error {
	// 发送关闭信号，停止Run方法的主循环
	close(p.done)

	return nil
}
