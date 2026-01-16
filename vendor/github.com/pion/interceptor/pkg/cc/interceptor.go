// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

// Package cc 实现了一个用于带宽估计的拦截器，可以与不同的带宽估计器一起使用。
package cc

import (
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/gcc"
	"github.com/pion/rtcp"
)

// Option 可用于设置CC（拥塞控制）拦截器的初始选项。
type Option func(*Interceptor) error

// BandwidthEstimatorFactory 创建新的带宽估计器。
type BandwidthEstimatorFactory func() (BandwidthEstimator, error)

// BandwidthEstimator 是由NewPeerConnectionCallback返回的接口，
// 可用于查询当前带宽指标并手动添加反馈。
type BandwidthEstimator interface {
	// AddStream 添加一个新的RTP流到带宽估计器
	AddStream(*interceptor.StreamInfo, interceptor.RTPWriter) interceptor.RTPWriter
	// WriteRTCP 写入RTCP包（包含反馈信息）到带宽估计器
	WriteRTCP([]rtcp.Packet, interceptor.Attributes) error
	// GetTargetBitrate 获取目标比特率
	GetTargetBitrate() int
	// OnTargetBitrateChange 设置目标比特率变化时的回调函数
	OnTargetBitrateChange(f func(bitrate int))
	// GetStats 获取带宽估计的统计信息
	GetStats() map[string]any
	// Close 关闭带宽估计器
	Close() error
}

// NewPeerConnectionCallback 返回指定ID的PeerConnection的带宽估计器。
type NewPeerConnectionCallback func(id string, estimator BandwidthEstimator)

// InterceptorFactory 是CC（拥塞控制）拦截器的工厂。
type InterceptorFactory struct {
	opts              []Option                    // 拦截器选项
	bweFactory        func() (BandwidthEstimator, error) // 带宽估计器工厂函数
	addPeerConnection NewPeerConnectionCallback    // 新连接回调函数
}

// NewInterceptor 返回一个新的CC拦截器工厂。
func NewInterceptor(factory BandwidthEstimatorFactory, opts ...Option) (*InterceptorFactory, error) {
	// 如果没有提供工厂函数，则使用默认的Google拥塞控制（GCC）
	if factory == nil {
		factory = func() (BandwidthEstimator, error) {
			return gcc.NewSendSideBWE()
		}
	}

	return &InterceptorFactory{
		opts:              opts,
		bweFactory:        factory,
		addPeerConnection: nil,
	}, nil
}

// OnNewPeerConnection 设置当创建新的CC拦截器时调用的回调函数。
func (f *InterceptorFactory) OnNewPeerConnection(cb NewPeerConnectionCallback) {
	f.addPeerConnection = cb
}

// NewInterceptor 返回一个新的CC拦截器实例。
func (f *InterceptorFactory) NewInterceptor(id string) (interceptor.Interceptor, error) {
	// 创建带宽估计器
	bwe, err := f.bweFactory()
	if err != nil {
		return nil, err
	}

	// 创建拦截器实例
	interceptorInstance := &Interceptor{
		NoOp:      interceptor.NoOp{},
		estimator: bwe,
		feedback:  make(chan []rtcp.Packet),
		close:     make(chan struct{}),
	}

	// 应用所有选项
	for _, opt := range f.opts {
		if err := opt(interceptorInstance); err != nil {
			return nil, err
		}
	}

	// 如果设置了回调函数，则调用
	if f.addPeerConnection != nil {
		f.addPeerConnection(id, interceptorInstance.estimator)
	}

	return interceptorInstance, nil
}

// Interceptor 实现了Google拥塞控制（GCC）算法。
type Interceptor struct {
	interceptor.NoOp         // 内嵌默认拦截器实现
	estimator   BandwidthEstimator  // 带宽估计器
	feedback    chan []rtcp.Packet  // RTCP反馈通道
	close       chan struct{}        // 关闭信号通道
}

// BindRTCPReader 允许修改任何传入的RTCP包。
// 每个发送者/接收者调用一次，但将来可能会改变。
// 返回的方法将每批数据包调用一次。
func (c *Interceptor) BindRTCPReader(reader interceptor.RTCPReader) interceptor.RTCPReader {
	return interceptor.RTCPReaderFunc(func(b []byte, a interceptor.Attributes) (int, interceptor.Attributes, error) {
		// 读取RTCP数据
		i, attr, err := reader.Read(b, a)
		if err != nil {
			return 0, nil, err
		}

		// 创建缓冲区并复制数据
		buf := make([]byte, i)
		copy(buf, b[:i])

		// 初始化属性
		if attr == nil {
			attr = make(interceptor.Attributes)
		}

		// 解析RTCP包
		pkts, err := attr.GetRTCPPackets(buf[:i])
		if err != nil {
			return 0, nil, err
		}

		// 将RTCP包写入带宽估计器进行处理
		if err = c.estimator.WriteRTCP(pkts, attr); err != nil {
			return 0, nil, err
		}

		return i, attr, nil
	})
}

// BindLocalStream 允许修改任何传出的RTP包。
// 每个本地流调用一次。返回的方法将每个RTP包调用一次。
func (c *Interceptor) BindLocalStream(
	info *interceptor.StreamInfo, writer interceptor.RTPWriter,
) interceptor.RTPWriter {
	// 将流添加到带宽估计器进行跟踪
	return c.estimator.AddStream(info, writer)
}

// Close 关闭拦截器和关联的带宽估计器。
func (c *Interceptor) Close() error {
	return c.estimator.Close()
}
