# WebRTC 纯视频接收示例

这是一个从完整Flutter WebRTC项目中裁剪出来的**纯视频接收**应用，专门用于接收和播放远程视频流。

## 功能特点

### ✅ 保留的核心功能
- **WebRTC连接建立** - PeerConnection创建和管理
- **远程视频接收** - onTrack事件处理
- **视频渲染播放** - RTCVideoRenderer显示
- **SDP处理** - 接收Offer，生成Answer
- **ICE协商** - 候选收集和交换
- **连接状态监控** - 实时状态显示

### ❌ 移除的功能
- 本地摄像头访问
- 本地麦克风录音
- 媒体发送功能
- 设备枚举
- 权限请求（相机/麦克风）

## 文件说明

### 核心文件
1. **`simple_video_receiver.dart`** - 最简洁的视频接收实现
2. **`video_receiver_only.dart`** - 功能完整的视频接收实现
3. **`main_video_receiver.dart`** - 独立运行的入口文件

### 配置文件
1. **`android/app/src/main/AndroidManifest.xml`** - 已移除相机/麦克风权限

## 快速开始

### 1. 运行纯接收应用
```dart
# 使用专门的入口文件
flutter run lib/main_video_receiver.dart
```

### 2. 测试视频接收
1. 点击"Start Connection"按钮建立WebRTC连接
2. 点击"Input Test Offer"按钮
3. 粘贴远程Offer SDP
4. 点击"Process Offer"处理Offer并生成Answer
5. 视频流将自动显示在屏幕上

## 使用场景

### 典型应用场景
- **直播观众端** - 只观看直播，不发送视频
- **监控查看端** - 查看远程监控摄像头
- **远程教育学生端** - 接收老师视频流
- **视频会议观众** - 参与会议但不发言

### 优势特点
- **零权限要求** - 不需要相机/麦克风权限
- **简化部署** - 减少设备兼容性问题
- **专注性能** - 优化视频接收和渲染
- **用户友好** - 无需担心隐私权限

## 核心代码结构

### 连接建立
```dart
// 创建只用于接收的PeerConnection
_peerConnection = await createPeerConnection(_configuration);

// 监听远程轨道（核心功能）
_peerConnection!.onTrack = _onTrack;
```

### 视频接收处理
```dart
void _onTrack(RTCTrackEvent event) {
  if (event.track.kind == 'video' && event.streams.isNotEmpty) {
    // 将远程视频流附加到渲染器
    setState(() {
      _remoteRenderer.srcObject = event.streams[0];
      _videoStatus = 'Video received';
    });
  }
}
```

### Offer处理流程
```dart
Future<void> _handleOffer(String offerSdp) async {
  // 1. 设置远程描述
  await _peerConnection!.setRemoteDescription(
    RTCSessionDescription(offerSdp, 'offer'),
  );

  // 2. 创建Answer
  RTCSessionDescription answer = await _peerConnection!.createAnswer({});

  // 3. 设置本地描述
  await _peerConnection!.setLocalDescription(answer);

  // Answer准备发送给远端
}
```

## 权限配置

### AndroidManifest.xml 简化
```xml
<!-- 只保留必要的网络权限 -->
<uses-permission android:name="android.permission.INTERNET" />
<uses-permission android:name="android.permission.ACCESS_NETWORK_STATE" />

<!-- 移除这些权限 -->
<!-- <uses-permission android:name="android.permission.CAMERA" /> -->
<!-- <uses-permission android:name="android.permission.RECORD_AUDIO" /> -->
```

## 与完整版的区别

| 功能 | 完整版 | 纯接收版 |
|------|--------|----------|
| 摄像头访问 | ✅ | ❌ |
| 麦克风录音 | ✅ | ❌ |
| 本地视频显示 | ✅ | ❌ |
| 远程视频接收 | ✅ | ✅ |
| 音频接收播放 | ✅ | ✅ |
| 连接管理 | ✅ | ✅ |
| ICE协商 | ✅ | ✅ |
| SDP交换 | ✅ | ✅ |

## 扩展建议

### 可选功能扩展
1. **信令服务器集成** - 替换手动SDP输入
2. **连接质量监控** - 添加视频质量统计
3. **多路视频支持** - 同时接收多个视频流
4. **录制功能** - 将接收的视频保存到本地
5. **音频可视化** - 添加音频波形显示

### 性能优化建议
1. **硬件加速** - 启用GPU视频解码
2. **自适应码率** - 根据网络状况调整
3. **缓冲优化** - 减少视频延迟
4. **内存管理** - 及时释放不用的资源

## 测试方法

### 使用WebRTC测试工具
1. 打开WebRTC测试网站（如 https://test.webrtc.org/）
2. 在浏览器中创建Offer
3. 复制生成的Offer SDP
4. 在应用中粘贴并处理
5. 将生成的Answer复制回浏览器
6. 视频连接建立后即可看到画面

### 本地测试
可以使用两台设备或模拟器进行测试，一台作为发送端，一台作为接收端。

## 部署建议

### 生产环境配置
1. **TURN服务器** - 配置可靠的TURN服务器
2. **HTTPS证书** - 确保信令服务器使用HTTPS
3. **性能监控** - 添加连接质量监控
4. **错误处理** - 完善异常情况处理
5. **用户界面** - 优化用户体验

这套纯接收方案专注于核心的视频接收功能，代码简洁，易于集成和部署。