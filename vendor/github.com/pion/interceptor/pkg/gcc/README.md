  ### 关键逻辑

1. send_side_bwe.go/WriteRTCP 获取反馈数据把数据发给丢包估计和延时估计模块
   1. 延时逻辑send_side_bwe.go/updateDelayEstimate
      1. arrival_group_accumulator.go/run 进行分组 把分好的组传给slope_estimator.go里的onArrivalGroup 
      2. slope_estimator.go/onArrivalGroup 进行基于实际数据算出来的延时 传给kalman.go里的updateEstimate 
      3. kalman.go/updateEstimate 使用传过来的延时进行卡尔曼滤波避免数据波动过大 把数据再传给overuse_detector.go里的onDelayStats
      4. overuse_detector.go里的onDelayStats进行状态检测，检测当前是否过载还是空闲把状态和卡尔曼预估的码率传给rate_controller.go的onDelayStats
      5. rate_controller.go的onDelayStats 进行加性增加（就是缓慢增加）和乘性减少（快速减少）把计算出来的码率传给send_side_bwe.go的onDelayUpdate
   2. 丢包逻辑send_side_bwe.go/updateLossEstimate
      1. 根据丢包情况算出来的码率返回给send_side_bwe.go的onDelayUpdate
2. send_side_bwe.go的onDelayUpdate把算出来的码率传给pacer和onTargetBitrateChange（用户回调函数，借机调整码率，但是要注意回调的码率不能全部设置为编码器码率因为还有nack和fec，常用80%，否则会卡死），码率传给了leaky_bucket_pacer.go/SetTargetBitrate
3. leaky_bucket_pacer.go/SetTargetBitrate 将会通过码率修改漏桶平滑器的大小

### 核心参数

    1. 比特率相关参数（最重要的）

  // 最终输出参数
  TargetBitrate    int     // 最终目标比特率（bps）- **最重要**
  latestBitrate    int     // SendSideBWE中的当前比特率

    2. 延迟相关参数

  // 延迟测量和估计
  Measurement      time.Duration  // 原始IGDV测量值（组间延迟变化）
  Estimate         time.Duration  // 卡尔曼滤波后的延迟估计
  Threshold        time.Duration  // 自适应阈值（判断拥塞的基准）
  LastReceiveDelta time.Duration  // 包接收间隔

    3. 网络状态参数

  // 使用率和状态
  Usage    usage  // 网络使用状态：usageNormal/usageOver/usageUnder
  State    state  // 控制状态：stateIncrease/stateDecrease/stateHold

    4. 丢包率参数

  // 丢包统计
  AverageLoss   float64  // 平均丢包率（0-1之间）
  TargetBitrate int      // 基于丢包率的目标比特率

    5. 关键常量参数

  // AIMD 参数
  beta = 0.85              // 乘性减少因子（拥塞时降到85%）
  increaseFactor = 1.05    // 丢包控制增加因子（5%）

  // 阈值参数
  increaseLossThreshold = 0.02    // 丢包增加阈值（2%）
  decreaseLossThreshold = 0.10    // 丢包减少阈值（10%）

  // 卡尔曼滤波参数
  chi = 0.001              // 自适应系数，控制不确定性更新速度

  推荐记录的核心参数组合

  // 最简核心参数集
  type GCCCoreStats struct {
      Timestamp      time.Time     // 记录时间
      TargetBitrate  int          // 最终目标比特率（kbps）
      DelayEstimate  time.Duration // 延迟估计值（ms）
      NetworkUsage   string       // 网络状态（normal/over/under）
      ControlState   string       // 控制状态（increase/decrease/hold）
      LossRate       float64      // 丢包率（百分比）
  }

  // 详细参数集（用于深入分析）
  type GCCDetailedStats struct {
      Timestamp         time.Time     // 记录时间

​      // 比特率信息
​      FinalBitrate      int          // 最终比特率
​      DelayBasedBitrate int          // 基于延迟的比特率
​      LossBasedBitrate  int          // 基于丢包的比特率
​      ReceivedRate      int          // 接收速率

​      // 延迟信息
​      DelayMeasurement  time.Duration // 原始延迟测量
​      DelayEstimate     time.Duration // 滤波后延迟
​      DelayThreshold    time.Duration // 当前阈值

​      // 网络状态
​      NetworkUsage      usage        // 使用状态
​      ControlState      state        // 控制状态
​      LossRate          float64      // 丢包率

​      // 内部参数
​      KalmanGain        float64      // 卡尔曼增益
​      MeasurementUncertainty float64 // 测量不确定性
  }

  如何在代码中添加记录

  可以在 send_side_bwe.go 的 onDelayUpdate 函数中添加日志：

  func (e *SendSideBWE) onDelayUpdate(delayStats DelayStats) {
      // ... 原有代码 ...

​      // 添加核心参数记录
​      log.Printf("GCC Core Stats: "+
​          "TargetBitrate=%d kbps, "+
​          "DelayEstimate=%v ms, "+
​          "Usage=%s, "+
​          "State=%s, "+
​          "LossRate=%.2f%%",
​          bitrate/1000,
​          delayStats.Estimate.Milliseconds(),
​          delayStats.Usage.String(),
​          delayStats.State.String(),
​          lossStats.AverageLoss*100)
  }

  观察要点

    1. 比特率变化：观察 TargetBitrate 如何随网络状况变化
    2. 延迟趋势：DelayEstimate 上升表明网络拥塞
    3. 状态转换：Usage 和 State 的变化时机
    4. 算法响应：丢包率变化后比特率的调整速度



1. 