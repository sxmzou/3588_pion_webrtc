// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package flexfec

// FecOption 是用于设置 FEC 编码器拦截器初始选项的函数类型
// 这种模式允许使用函数式选项来配置拦截器
type FecOption func(d *FecInterceptor) error

// NumMediaPackets 设置在生成下一批 FEC 包之前要累积的媒体包数量
// 参数 numMediaPackets：媒体包的数量
// 返回一个配置函数
func NumMediaPackets(numMediaPackets uint32) FecOption {
	return func(f *FecInterceptor) error {
		f.numMediaPackets = numMediaPackets
		return nil
	}
}

// NumFECPackets 设置为每批媒体包生成的 FEC 包数量
// 参数 numFecPackets：FEC 包的数量
// 返回一个配置函数
func NumFECPackets(numFecPackets uint32) FecOption {
	return func(f *FecInterceptor) error {
		f.numFecPackets = numFecPackets
		return nil
	}
}

// FECEncoderFactory 设置用于构建 FEC 编码器的自定义工厂
// 参数 factory：实现了 EncoderFactory 接口的编码器工厂
// 返回一个配置函数
func FECEncoderFactory(factory EncoderFactory) FecOption {
	return func(f *FecInterceptor) error {
		f.encoderFactory = factory
		return nil
	}
}
