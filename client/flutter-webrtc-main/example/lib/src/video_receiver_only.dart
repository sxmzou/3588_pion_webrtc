import 'dart:async';
import 'dart:convert';
import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter/material.dart';
import 'package:flutter_webrtc/flutter_webrtc.dart';
import 'package:web_socket_channel/web_socket_channel.dart';

/*
 * 视频接收专用示例 - 只接收和播放远程视频
 */
class VideoReceiverOnly extends StatefulWidget {
  static String tag = 'video_receiver_only';

  @override
  _VideoReceiverOnlyState createState() => _VideoReceiverOnlyState();
}

class _VideoReceiverOnlyState extends State<VideoReceiverOnly> {
  RTCPeerConnection? _peerConnection;
  final _remoteRenderer = RTCVideoRenderer();
  bool _isConnected = false;
  bool _isReceiving = false;
  String? _receivedSdp;
  String _statusText = 'Ready to receive video';

  // ICE连接信息
  String _currentIceType = 'None';
  String _currentIceAddress = 'None';
  String _iceConnectionState = 'Disconnected';
  String _peerConnectionState = 'Closed';

  // WebSocket相关变量
  WebSocketChannel? _webSocketChannel;
  bool _isWebSocketConnected = false;
  String _webSocketStatus = 'WebSocket disconnected';
  final TextEditingController _webSocketLogController = TextEditingController();
  final TextEditingController _webSocketMessageController = TextEditingController();
  final TextEditingController _webSocketUrlController = TextEditingController(text: 'ws://192.168.50.35:8084?userId=client');

  // 相机状态 - 保留用于远程切换
  bool _isFrontCamera = true;

  // 连接模式选择
  bool _useRelayMode = false; // false=host, true=relay


  // 更新WebSocket地址
  void _updateWebSocketUrls() {
    if (_useRelayMode) {
      _webSocketUrlController.text = 'ws://1.94.209.103:8085';
    } else {
      _webSocketUrlController.text = 'ws://192.168.50.35:8083';
    }
  }

  // 获取当前ICE配置
  Map<String, dynamic> get _currentConfiguration {
    if (_useRelayMode) {
      // 中继模式：使用STUN/TURN服务器，iceTransportPolicy设置为relay
      return {
        'iceServers': [
          {
            'urls': 'turn:1.94.209.103:3478',
            'username': 'username1',
            'credential': 'key1',
          },
        ],
        'sdpSemantics': 'unified-plan',
        'iceCandidatePoolSize': 10,
        'iceTransportPolicy': 'relay',
        'bundlePolicy': 'max-bundle',
        'rtcpMuxPolicy': 'require',
      };
    } else {
      // host模式：不使用STUN/TURN服务器
      return {
        'iceServers': [],
        'sdpSemantics': 'unified-plan',
        'iceCandidatePoolSize': 10,
        'bundlePolicy':  'balanced',  
        'rtcpMuxPolicy': 'require',
      };
    }
  }


  @override
  void initState() {
    super.initState();
    _initRenderers();
  }

  @override
  void deactivate() {
    super.deactivate();
    _cleanup(); // Fire-and-forget cleanup on deactivate
  }

  Future<void> _initRenderers() async {
    try {
      await _remoteRenderer.initialize();
      setState(() {
        _statusText = 'Renderer initialized, ready to connect';
      });
    } catch (e) {
      setState(() {
        _statusText = 'Failed to initialize renderer: $e';
      });
    }
  }



  // 接收到远程轨道时的处理
  void _onTrack(RTCTrackEvent event) {
    if (event.track.kind == 'video') {
      setState(() {
        _remoteRenderer.srcObject = event.streams[0];
        _isReceiving = true;
        _statusText = 'Receiving video stream';
      });
    }

    if (event.track.kind == 'audio') {
      setState(() {
        _statusText = 'Receiving audio and video streams';
      });
    }
  }

  // ICE候选处理
  void _onIceCandidate(RTCIceCandidate candidate) {
    // 发送ICE候选信息到WebSocket
    String candidateStr = candidate.candidate ?? '';
    Map<String, String> iceData = {
      'candidate': candidateStr,
      'sdpMid': candidate.sdpMid ?? '',
      'sdpMLineIndex': candidate.sdpMLineIndex.toString(),
    };

    // 解析ICE候选信息
    if (candidateStr.isNotEmpty) {
      print('===== LOCAL ICE CANDIDATE =====');
      print('Candidate: $candidateStr');

      // 解析候选者信息
      List<String> parts = candidateStr.split(' ');
      if (parts.length >= 5) {
        String foundation = parts[0];
        int component = int.tryParse(parts[1]) ?? 0;
        String protocol = parts[2].toLowerCase(); // udp/tcp
        int priority = int.tryParse(parts[3]) ?? 0;
        String address = parts[4];
        int port = int.tryParse(parts[5]) ?? 0;
        String type = 'host'; // 默认类型

        // 查找 typ 字段
        for (int i = 6; i < parts.length; i++) {
          if (parts[i] == 'typ' && i + 1 < parts.length) {
            type = parts[i + 1];
            break;
          }
        }

        // 更新UI显示当前的ICE信息
        setState(() {
          _currentIceType = '${type.toUpperCase()} ($protocol)';
          _currentIceAddress = '$address:$port';
        });
      }
    }

    _sendWebSocketMessage('ice-candidate', iceData);
  }

  // 连接状态监听
  void _onConnectionState(RTCPeerConnectionState state) {
    String statusText;
    switch (state) {
      case RTCPeerConnectionState.RTCPeerConnectionStateConnected:
        statusText = 'Connected to remote peer';
        break;
      case RTCPeerConnectionState.RTCPeerConnectionStateConnecting:
        statusText = 'Connecting to remote peer...';
        break;
      case RTCPeerConnectionState.RTCPeerConnectionStateDisconnected:
        statusText = 'Disconnected from remote peer';
        break;
      case RTCPeerConnectionState.RTCPeerConnectionStateFailed:
        statusText = 'Connection failed';
        break;
      case RTCPeerConnectionState.RTCPeerConnectionStateClosed:
        statusText = 'Connection closed';
        break;
      default:
        statusText = 'Connection state: $state';
    }
    setState(() {
      _statusText = statusText;
    });
  }

  // ICE连接状态监听
  void _onIceConnectionState(RTCIceConnectionState state) {}

  // 信令状态监听
  void _onSignalingState(RTCSignalingState state) {}



  Future<void> _cleanup() async {
    try {
      setState(() {
        _statusText = 'Cleaning up...';
      });

      // Close WebSocket connection
      await _webSocketChannel?.sink.close();
      _webSocketChannel = null;

      await _peerConnection?.close();
      _peerConnection?.dispose();
      _peerConnection = null;

      _remoteRenderer.srcObject = null;
      await _remoteRenderer.dispose();

      // Dispose WebSocket controllers
      _webSocketLogController.dispose();
      _webSocketMessageController.dispose();
      _webSocketUrlController.dispose();

      setState(() {
        _isConnected = false;
        _isReceiving = false;
        _isWebSocketConnected = false;
        _receivedSdp = null;
        _statusText = 'Cleanup completed';
        _currentIceType = 'None';
        _currentIceAddress = 'None';
        _iceConnectionState = 'Disconnected';
        _peerConnectionState = 'Closed';
      });
    } catch (e) {
      // Error during cleanup
    }
  }

  Future<void> _reset() async {
    await _cleanup();
    await _initRenderers();
  }

  // 连接WebSocket方法
  Future<void> _connectWebSocket() async {
    try {
      final url = _webSocketUrlController.text.trim();
      if (url.isEmpty) {
        setState(() {
          _webSocketStatus = 'Please enter WebSocket URL';
          _webSocketLogController.text += 'Error: WebSocket URL is empty\n';
        });
        return;
      }

      setState(() {
        _webSocketStatus = 'Connecting to WebSocket...';
        _webSocketLogController.text += 'Connecting to $url\n';
      });

      final channel = WebSocketChannel.connect(
        Uri.parse(url),
      );

      _webSocketChannel = channel;

      // 监听WebSocket消息
      channel.stream.listen(
        (dynamic message) {
          setState(() {
            _webSocketLogController.text += 'WebSocket Received: $message\n';
          });

          // 处理接收到的JSON消息
          _handleWebSocketMessage(message);
        },
        onError: (error) {
          setState(() {
            _webSocketStatus = 'WebSocket error: $error';
            _isWebSocketConnected = false;
            _webSocketLogController.text += 'Error: $error\n';
          });
        },
        onDone: () {
          setState(() {
            _webSocketStatus = 'WebSocket disconnected';
            _isWebSocketConnected = false;
            _webSocketLogController.text += 'Connection closed\n';
          });
        },
      );

      setState(() {
        _webSocketStatus = 'WebSocket connected';
        _isWebSocketConnected = true;
        _webSocketLogController.text += 'Connected successfully\n';
      });

      // 连接成功后等待用户操作
    } catch (e) {
      setState(() {
        _webSocketStatus = 'WebSocket connection failed: $e';
        _isWebSocketConnected = false;
        _webSocketLogController.text += 'Connection failed: $e\n';
      });
    }
  }

  
  // 发送WebSocket消息的通用方法
  void _sendWebSocketMessage(String type, dynamic message) {
    if (_webSocketChannel != null && _isWebSocketConnected) {
      Map<String, dynamic> jsonData = {
        'type': type,
        'message': message,
      };
      String jsonString = jsonEncode(jsonData);
      _webSocketChannel!.sink.add(jsonString);

      setState(() {
        _webSocketLogController.text += 'Sent WebSocket message - Type: $type\n';
      });
    } else {
      setState(() {
        _webSocketLogController.text += 'Cannot send message: WebSocket not connected\n';
      });
      print('Cannot send WebSocket message: Not connected');
    }
  }

  // 创建PeerConnection并发送createPeerConnection消息
  Future<void> _createPeerConnection() async {
    try {
      setState(() {
        _statusText = 'Creating peer connection...';
        _webSocketLogController.text += 'Creating peer connection...\n';
        _webSocketLogController.text += 'Configuration: ${_currentConfiguration}\n';
      });

      // 创建PeerConnection
      _peerConnection = await createPeerConnection(_currentConfiguration);

      // 添加数据通道（这会创建一个可以用于BUNDLE的数据流）
      RTCDataChannel dataChannel = await _peerConnection!.createDataChannel(
        'control',
        RTCDataChannelInit()
      );

      // 监听数据通道事件
      dataChannel.onMessage = (RTCDataChannelMessage message) {
        print('Data channel message received: ${message.text}');
        setState(() {
          _webSocketLogController.text += 'Data channel message: ${message.text}\n';
        });
      };

      dataChannel.onState = (RTCDataChannelState state) {
        print('Data channel state: $state');
        setState(() {
          _webSocketLogController.text += 'Data channel state: $state\n';
        });
      };

      // 设置事件监听
      _peerConnection!.onTrack = _onTrack;
      _peerConnection!.onIceCandidate = _onIceCandidate;
      _peerConnection!.onConnectionState = _onConnectionState;
      _peerConnection!.onIceConnectionState = _onIceConnectionState;


      // 监听远程数据通道
      _peerConnection!.onDataChannel = (RTCDataChannel channel) {
        print('Remote data channel received: ${channel.label}');
        setState(() {
          _webSocketLogController.text += 'Remote data channel: ${channel.label}\n';
        });
      };

      setState(() {
        _isConnected = true;
        _statusText = 'Peer connection created, creating offer...';
        _webSocketLogController.text += 'Peer connection created successfully\n';
        _webSocketLogController.text += 'Data channel created: control\n';
      });

      // 创建offer
       RTCSessionDescription offer = await _peerConnection!.createOffer({
          'offerToReceiveAudio': false,
          'offerToReceiveVideo': false,
        });

      // 设置本地描述
      await _peerConnection!.setLocalDescription(offer);

      setState(() {
        _statusText = 'Offer created, sending createPeerConnection message...';
        _webSocketLogController.text += 'Offer created with SDP:\n${offer.sdp?.substring(0, 100)}...\n';
      });

      // 发送createPeerConnection消息和offer
      _sendWebSocketMessage('createPeerConnection', offer.sdp!);

      setState(() {
        _statusText = 'createPeerConnection message sent';
        _webSocketLogController.text += 'createPeerConnection message sent successfully\n';
      });

    } catch (e) {
      setState(() {
        _statusText = 'Failed to create peer connection: $e';
        _webSocketLogController.text += 'Error: $e\n';
      });
      print('Failed to create peer connection: $e');
    }
  }

  // 添加视频流并发送addVideo消息
  Future<void> _addVideo() async {
    try {
      if (_peerConnection == null) {
        setState(() {
          _statusText = 'Please create peer connection first';
          _webSocketLogController.text += 'Error: No peer connection available\n';
        });
        return;
      }

      setState(() {
        _statusText = 'Adding video track...';
        _webSocketLogController.text += 'Adding video track...\n';
      });

      // 只有在没有transceivers时才添加新的

       // 添加video和audio transceiver
        await _peerConnection!.addTransceiver(
          kind: RTCRtpMediaType.RTCRtpMediaTypeVideo,
          init: RTCRtpTransceiverInit(direction: TransceiverDirection.RecvOnly),
        );
        await _peerConnection!.addTransceiver(
          kind: RTCRtpMediaType.RTCRtpMediaTypeAudio,
          init: RTCRtpTransceiverInit(direction: TransceiverDirection.RecvOnly),
        );


        // 创建offer
       RTCSessionDescription offer = await _peerConnection!.createOffer();

      // 设置本地描述
      await _peerConnection!.setLocalDescription(offer);

      setState(() {
        _statusText = 'Video added, sending addVideo message...';
        _webSocketLogController.text += 'Video added, creating offer for addVideo...\n';
      });

      // 发送addVideo消息和offer
      _sendWebSocketMessage('addVideo', offer.sdp!);

      setState(() {
        _statusText = 'addVideo message sent';
        _webSocketLogController.text += 'addVideo message sent successfully\n';
      });

    } catch (e) {
      setState(() {
        _statusText = 'Failed to add video: $e';
        _webSocketLogController.text += 'Error: $e\n';
      });
      print('Failed to add video: $e');
    }
  }

  // 移除视频流并发送removeVideo消息
  Future<void> _removeVideo() async {
    try {
      if (_peerConnection == null) {
        setState(() {
          _statusText = 'Please create peer connection first';
          _webSocketLogController.text += 'Error: No peer connection available\n';
        });
        return;
      }

      setState(() {
        _statusText = 'Removing video track...';
        _webSocketLogController.text += 'Removing video track...\n';
      });

      // 只设置视频transceiver为inactive状态，保持音频transceiver激活
      var transceivers = await _peerConnection!.getTransceivers();
      for (var transceiver in transceivers) {
      await transceiver.setDirection(TransceiverDirection.Inactive);
      }

      // 创建offer (移除video的offer会在服务器端处理)
       RTCSessionDescription offer = await _peerConnection!.createOffer();

      // 设置本地描述
      await _peerConnection!.setLocalDescription(offer);

      setState(() {
        _statusText = 'Video removed, sending removeVideo message...';
        _webSocketLogController.text += 'Video removed, creating offer for removeVideo...\n';
      });

      // 发送removeVideo消息和offer
      _sendWebSocketMessage('createPeerConnection', {'sdp': offer.sdp!});

      setState(() {
        _statusText = 'removeVideo message sent';
        _webSocketLogController.text += 'removeVideo message sent successfully\n';
      });

    } catch (e) {
      setState(() {
        _statusText = 'Failed to remove video: $e';
        _webSocketLogController.text += 'Error: $e\n';
      });
      print('Failed to remove video: $e');
    }
  }

  // 处理WebSocket消息
  void _handleWebSocketMessage(dynamic message) {
    try {
      // 解析JSON消息
      Map<String, dynamic> jsonData = jsonDecode(message);
      String type = jsonData['type'] ?? '';
      dynamic messageData = jsonData['message'];

      setState(() {
        _webSocketLogController.text += 'Received WebSocket message - Type: $type\n';
      });

      // 根据消息类型处理
      switch (type) {
        case 'answer':
          _handleRemoteAnswer(messageData.toString());
          break;
        case 'switchCamera':
          _handleSwitchCamera(messageData);
          break;
        case 'close':
          _handleClose();
          break;
        default:
          setState(() {
            _webSocketLogController.text += 'Unknown message type: $type\n';
          });
          print('Unknown message type: $type');
      }
    } catch (e) {
      setState(() {
        _webSocketLogController.text += 'Failed to parse JSON message: $e\n';
      });
      print('Failed to parse JSON message: $e');
    }
  }

  // 处理远程answer
  Future<void> _handleRemoteAnswer(String answerSdp) async {
    try {
      setState(() {
        _statusText = 'Processing remote answer...';
        _webSocketLogController.text += 'Processing remote answer...\n';
        _webSocketLogController.text += 'Received SDP (first 100 chars): ${answerSdp.length > 100 ? answerSdp.substring(0, 100) : answerSdp}...\n';
      });

      if (_peerConnection == null) {
        setState(() {
          _webSocketLogController.text += 'No peer connection available\n';
        });
        return;
      }

      // 设置远程描述
      RTCSessionDescription answer = RTCSessionDescription(answerSdp, 'answer');
      await _peerConnection!.setRemoteDescription(answer);

      setState(() {
        _statusText = 'Remote answer set successfully';
        _webSocketLogController.text += 'Remote answer set successfully\n';
        _webSocketLogController.text += 'Connection state: ${_peerConnection!.connectionState}\n';
        _receivedSdp = answerSdp;
      });

      print('Remote answer processed successfully');
    } catch (e) {
      setState(() {
        _statusText = 'Failed to process remote answer: $e';
        _webSocketLogController.text += 'Error processing remote answer: $e\n';
      });
      print('Failed to process remote answer: $e');
    }
  }


  // Switch camera - 发送switchCamera消息
  Future<void> _switchCamera() async {
    try {
      setState(() {
        _statusText = 'Switching camera...';
        _webSocketLogController.text += 'Sending switchCamera message\n';
      });

      // 发送switchCamera消息（无参数）
      _sendWebSocketMessage('switchCamera', {});

      setState(() {
        _statusText = 'switchCamera message sent';
        _webSocketLogController.text += 'switchCamera message sent successfully\n';
      });

      // 切换本地相机状态
      _isFrontCamera = !_isFrontCamera;

    } catch (e) {
      setState(() {
        _statusText = 'Failed to switch camera: $e';
        _webSocketLogController.text += 'Error: $e\n';
      });
      print('Failed to switch camera: $e');
    }
  }

  // Close - 发送close消息
  Future<void> _close() async {
    try {
      setState(() {
        _statusText = 'Closing connection...';
        _webSocketLogController.text += 'Sending close message\n';
      });

      // 发送close消息（无参数）
      _sendWebSocketMessage('close', {});

      setState(() {
        _statusText = 'close message sent';
        _webSocketLogController.text += 'close message sent successfully\n';
      });

    } catch (e) {
      setState(() {
        _statusText = 'Failed to close connection: $e';
        _webSocketLogController.text += 'Error: $e\n';
      });
      print('Failed to close connection: $e');
    }
  }

  // 处理接收到的switchCamera消息
  void _handleSwitchCamera(dynamic messageData) {
    try {
      setState(() {
        _statusText = 'Camera switched remotely';
        _webSocketLogController.text += 'Received switchCamera response: ${messageData.toString()}\n';
        _webSocketLogController.text += 'Camera has been switched on remote device\n';
      });
      print('Remote camera switched: $messageData');
    } catch (e) {
      setState(() {
        _webSocketLogController.text += 'Error handling switchCamera: $e\n';
      });
      print('Failed to handle switchCamera: $e');
    }
  }

  // 处理接收到的close消息
  void _handleClose() {
    try {
      setState(() {
        _statusText = 'Connection closed remotely';
        _webSocketLogController.text += 'Received close message from remote device\n';
        _webSocketLogController.text += 'Closing local connection...\n';
      });

      // 关闭本地连接
      _cleanup();

      print('Remote connection closed');
    } catch (e) {
      setState(() {
        _webSocketLogController.text += 'Error handling close: $e\n';
      });
      print('Failed to handle close: $e');
    }
  }

  
  // 断开WebSocket连接并发送leave消息
  Future<void> _disconnectWebSocket() async {
    try {
      // 发送leave消息
      if (_isWebSocketConnected && _webSocketChannel != null) {
        Map<String, String> leaveMessage = {
          'type': 'close',
          'message': '',
        };
        String leaveJson = jsonEncode(leaveMessage);
        _webSocketChannel!.sink.add(leaveJson);
        setState(() {
          _webSocketLogController.text += 'Sent leave message before disconnecting\n';
        });
      }

      await _webSocketChannel?.sink.close();
      setState(() {
        _webSocketStatus = 'WebSocket disconnected';
        _isWebSocketConnected = false;
        _webSocketLogController.text += 'Manually disconnected\n';
      });
      print('WebSocket disconnected manually');
    } catch (e) {
      setState(() {
        _webSocketStatus = 'WebSocket disconnection error: $e';
        _webSocketLogController.text += 'Disconnection error: $e\n';
      });
      print('Error disconnecting WebSocket: $e');
    }
  }

  
  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text('Video Receiver Only'),
        backgroundColor: Colors.blue,
        foregroundColor: Colors.white,
        actions: [
          IconButton(
            icon: Icon(Icons.refresh),
            onPressed: _reset,
            tooltip: 'Reset',
          ),
        ],
      ),
      floatingActionButton: FloatingActionButton(
        onPressed: () => _showOfferInputDialog(context),
        child: Icon(Icons.add),
        backgroundColor: Colors.blue,
        foregroundColor: Colors.white,
        tooltip: 'Input Remote Offer',
      ),
      body: SingleChildScrollView(
        child: Column(
          children: [
          // 状态栏
          Container(
            width: double.infinity,
            padding: EdgeInsets.all(16),
            color: Colors.grey[100],
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(
                      _isConnected ? Icons.wifi : Icons.wifi_off,
                      color: _isConnected ? Colors.green : Colors.red,
                    ),
                    SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        'Status: $_statusText',
                        style: TextStyle(fontWeight: FontWeight.bold),
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                  ],
                ),
                SizedBox(height: 8),
                Row(
                  children: [
                    _buildStatusChip('Mode: ${_useRelayMode ? 'Relay' : 'Host'}',
                                   _useRelayMode ? Colors.blue : Colors.green),
                    SizedBox(width: 8),
                    _buildStatusChip('PC: $_peerConnectionState',
                                   _peerConnectionState == 'Connected' ? Colors.green : Colors.orange),
                    SizedBox(width: 8),
                    _buildStatusChip('ICE: $_iceConnectionState',
                                   _iceConnectionState == 'Connected' ? Colors.green : Colors.orange),
                  ],
                ),
                SizedBox(height: 8),
                Row(
                  children: [
                    Icon(Icons.link, size: 16, color: Colors.grey[600]),
                    SizedBox(width: 4),
                    Text(
                      'Server: ${_useRelayMode ? '1.94.209.103:8085' : '192.168.50.35:8083'}',
                      style: TextStyle(fontSize: 12, color: Colors.grey[700]),
                    ),
                    if (_currentIceAddress != 'None') ...[
                      SizedBox(width: 16),
                      Icon(Icons.ice_skating, size: 16, color: Colors.grey[600]),
                      SizedBox(width: 4),
                      Text(
                        'ICE: $_currentIceAddress',
                        style: TextStyle(fontSize: 12, color: Colors.grey[700]),
                      ),
                      SizedBox(width: 16),
                      Icon(Icons.category, size: 16, color: Colors.grey[600]),
                      SizedBox(width: 4),
                      Container(
                        padding: EdgeInsets.symmetric(horizontal: 6, vertical: 2),
                        decoration: BoxDecoration(
                          color: _currentIceType.contains('RELAY') ? Colors.blue.withValues(alpha: 0.1) :
                                 _currentIceType.contains('SRFLX') ? Colors.orange.withValues(alpha: 0.1) :
                                 Colors.green.withValues(alpha: 0.1),
                          borderRadius: BorderRadius.circular(8),
                        ),
                        child: Text(
                          'Type: $_currentIceType',
                          style: TextStyle(
                            fontSize: 11,
                            color: _currentIceType.contains('RELAY') ? Colors.blue :
                                   _currentIceType.contains('SRFLX') ? Colors.orange :
                                   Colors.green,
                            fontWeight: FontWeight.w600,
                          ),
                        ),
                      ),
                    ],
                  ],
                ),
                if (_isReceiving)
                  Padding(
                    padding: EdgeInsets.only(top: 8),
                    child: Row(
                      children: [
                        Icon(Icons.play_circle, color: Colors.green),
                        SizedBox(width: 8),
                        Text('Receiving video stream', style: TextStyle(color: Colors.green)),
                      ],
                    ),
                  ),
              ],
            ),
          ),

          // 连接模式选择
          Container(
            margin: EdgeInsets.all(16),
            padding: EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: Colors.blue[50],
              borderRadius: BorderRadius.circular(8),
              border: Border.all(color: Colors.blue[200]!),
            ),
            child: Row(
              children: [
                Icon(Icons.settings_ethernet, color: Colors.blue),
                SizedBox(width: 8),
                Text(
                  'Connection Mode:',
                  style: TextStyle(fontWeight: FontWeight.bold),
                ),
                SizedBox(width: 8),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      GestureDetector(
                        onTap: () {
                          setState(() {
                            _useRelayMode = false;
                            _updateWebSocketUrls();
                          });
                        },
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(
                              _useRelayMode ? Icons.radio_button_unchecked : Icons.radio_button_checked,
                              color: _useRelayMode ? Colors.grey : Colors.blue,
                            ),
                            SizedBox(width: 8),
                            Text(
                              'Host (Local)',
                              style: TextStyle(
                                color: _useRelayMode ? Colors.grey : Colors.blue,
                                fontWeight: _useRelayMode ? FontWeight.normal : FontWeight.bold,
                              ),
                            ),
                          ],
                        ),
                      ),
                      SizedBox(height: 8),
                      GestureDetector(
                        onTap: () {
                          setState(() {
                            _useRelayMode = true;
                            _updateWebSocketUrls();
                          });
                        },
                        child: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Icon(
                              _useRelayMode ? Icons.radio_button_checked : Icons.radio_button_unchecked,
                              color: _useRelayMode ? Colors.blue : Colors.grey,
                            ),
                            SizedBox(width: 8),
                            Text(
                              'Relay (Remote)',
                              style: TextStyle(
                                color: _useRelayMode ? Colors.blue : Colors.grey,
                                fontWeight: _useRelayMode ? FontWeight.bold : FontWeight.normal,
                              ),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),

          // 视频渲染区域
          Container(
            height: 300,
            child: Container(
              margin: EdgeInsets.all(16),
              decoration: BoxDecoration(
                border: Border.all(color: Colors.grey, width: 2),
                borderRadius: BorderRadius.circular(12),
                color: Colors.black,
              ),
              child: ClipRRect(
                borderRadius: BorderRadius.circular(10),
                child: _remoteRenderer.srcObject != null
                    ? RTCVideoView(
                        _remoteRenderer,
                        objectFit: RTCVideoViewObjectFit.RTCVideoViewObjectFitContain,
                      )
                    : Center(
                        child: Column(
                          mainAxisAlignment: MainAxisAlignment.center,
                          children: [
                            Icon(
                              Icons.videocam_off,
                              size: 80,
                              color: Colors.white54,
                            ),
                            SizedBox(height: 16),
                            Text(
                              'No video stream received',
                              style: TextStyle(
                                color: Colors.white54,
                                fontSize: 18,
                              ),
                            ),
                            SizedBox(height: 8),
                            Text(
                              'Click the + button to input remote offer',
                              style: TextStyle(
                                color: Colors.white38,
                                fontSize: 14,
                              ),
                            ),
                          ],
                        ),
                      ),
              ),
            ),
          ),

          // 控制面板标题
          Container(
            margin: EdgeInsets.fromLTRB(16, 8, 16, 8),
            child: Row(
              children: [
                Icon(Icons.settings, color: Colors.blue),
                SizedBox(width: 8),
                Text(
                  'Control Panel',
                  style: TextStyle(
                    fontWeight: FontWeight.bold,
                    fontSize: 16,
                  ),
                ),
              ],
            ),
          ),

                // WebSocket连接区域
          Container(
            margin: EdgeInsets.fromLTRB(16, 8, 16, 8),
            padding: EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: Colors.blue[50],
              borderRadius: BorderRadius.circular(8),
              border: Border.all(color: Colors.blue[200]!),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                      Row(
                        children: [
                          Icon(
                            _isWebSocketConnected ? Icons.link : Icons.link_off,
                            color: _isWebSocketConnected ? Colors.blue : Colors.red,
                            size: 20,
                          ),
                          SizedBox(width: 8),
                          Text(
                            'WebSocket Connection',
                            style: TextStyle(
                              fontWeight: FontWeight.bold,
                              fontSize: 14,
                              color: _isWebSocketConnected ? Colors.blue : Colors.red,
                            ),
                          ),
                        ],
                      ),
                      SizedBox(height: 8),
                      Row(
                        children: [
                          Expanded(
                            child: TextField(
                              controller: _webSocketUrlController,
                              decoration: InputDecoration(
                                labelText: 'WebSocket URL',
                                hintText: 'ws://192.168.50.35:8083',
                                border: OutlineInputBorder(),
                                contentPadding: EdgeInsets.symmetric(horizontal: 12, vertical: 8),
                              ),
                              style: TextStyle(fontSize: 12),
                            ),
                          ),
                          SizedBox(width: 8),
                          ElevatedButton.icon(
                            onPressed: _isWebSocketConnected ? _disconnectWebSocket : _connectWebSocket,
                            icon: Icon(_isWebSocketConnected ? Icons.link_off : Icons.link, size: 16),
                            label: Text(_isWebSocketConnected ? 'Disconnect' : 'Connect'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: _isWebSocketConnected ? Colors.red : Colors.blue,
                              foregroundColor: Colors.white,
                            ),
                          ),
                        ],
                      ),
                    ],
                  ),
                ),

                // WebRTC控制区域
                Container(
                  margin: EdgeInsets.fromLTRB(16, 8, 16, 8),
                  padding: EdgeInsets.all(12),
                  decoration: BoxDecoration(
                    color: Colors.purple[50],
                    borderRadius: BorderRadius.circular(8),
                    border: Border.all(color: Colors.purple[200]!),
                  ),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Row(
                        children: [
                          Icon(Icons.settings_remote, color: Colors.purple, size: 20),
                          SizedBox(width: 8),
                          Text(
                            'WebRTC Controls',
                            style: TextStyle(
                              fontWeight: FontWeight.bold,
                              fontSize: 14,
                              color: Colors.purple,
                            ),
                          ),
                        ],
                      ),
                      SizedBox(height: 12),
                      Wrap(
                        spacing: 8,
                        runSpacing: 8,
                        children: [
                          ElevatedButton.icon(
                            onPressed: _createPeerConnection,
                            icon: Icon(Icons.video_call, size: 16),
                            label: Text('Create PC'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: Colors.blue,
                              foregroundColor: Colors.white,
                              minimumSize: Size(120, 36),
                            ),
                          ),
                          ElevatedButton.icon(
                            onPressed: _addVideo,
                            icon: Icon(Icons.add_box, size: 16),
                            label: Text('Add Video'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: Colors.green,
                              foregroundColor: Colors.white,
                              minimumSize: Size(120, 36),
                            ),
                          ),
                          ElevatedButton.icon(
                            onPressed: _removeVideo,
                            icon: Icon(Icons.remove_circle, size: 16),
                            label: Text('Remove Video'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: Colors.orange,
                              foregroundColor: Colors.white,
                              minimumSize: Size(120, 36),
                            ),
                          ),
                          ElevatedButton.icon(
                            onPressed: _switchCamera,
                            icon: Icon(Icons.flip_camera_android, size: 16),
                            label: Text('Switch Camera'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: Colors.teal,
                              foregroundColor: Colors.white,
                              minimumSize: Size(120, 36),
                            ),
                          ),
                          ElevatedButton.icon(
                            onPressed: _close,
                            icon: Icon(Icons.close, size: 16),
                            label: Text('Close'),
                            style: ElevatedButton.styleFrom(
                              backgroundColor: Colors.red,
                              foregroundColor: Colors.white,
                              minimumSize: Size(120, 36),
                            ),
                          ),
                        ],
                      ),
                    ],
                  ),
                ),

                // WebSocket日志区域
          Container(
            margin: EdgeInsets.fromLTRB(16, 8, 16, 16),
            padding: EdgeInsets.all(12),
            decoration: BoxDecoration(
              color: Colors.grey[50],
              borderRadius: BorderRadius.circular(8),
              border: Border.all(color: Colors.grey[200]!),
            ),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Icon(Icons.list_alt, color: Colors.grey[700], size: 20),
                    SizedBox(width: 8),
                    Text(
                      'WebSocket Log',
                      style: TextStyle(
                        fontWeight: FontWeight.bold,
                        fontSize: 14,
                        color: Colors.grey[700],
                      ),
                    ),
                  ],
                ),
                SizedBox(height: 8),
                Container(
                  height: 200,
                  padding: EdgeInsets.all(8),
                  decoration: BoxDecoration(
                    color: Colors.white,
                    border: Border.all(color: Colors.grey[300]!),
                    borderRadius: BorderRadius.circular(4),
                  ),
                  child: TextField(
                    controller: _webSocketLogController,
                    maxLines: null,
                    readOnly: true,
                    style: TextStyle(
                      fontFamily: 'monospace',
                      fontSize: 10,
                    ),
                    decoration: InputDecoration(
                      hintText: 'WebSocket log will appear here...',
                      border: InputBorder.none,
                      contentPadding: EdgeInsets.zero,
                    ),
                  ),
                ),
              ],
            ),
          ),
          ],
        ),
      ),
    );
  }

  Widget _buildStatusChip(String text, Color color) {
    return Container(
      padding: EdgeInsets.symmetric(horizontal: 8, vertical: 4),
      decoration: BoxDecoration(
        color: color.withValues(alpha: 0.1),
        border: Border.all(color: color.withValues(alpha: 0.5)),
        borderRadius: BorderRadius.circular(12),
      ),
      child: Text(
        text,
        style: TextStyle(
          fontSize: 12,
          color: color,
          fontWeight: FontWeight.w600,
        ),
      ),
    );
  }

  Widget _buildInfoRow(String label, String value) {
    return Padding(
      padding: EdgeInsets.symmetric(vertical: 2),
      child: Row(
        children: [
          SizedBox(
            width: 80,
            child: Text(
              '$label:',
              style: TextStyle(fontWeight: FontWeight.w500),
            ),
          ),
          Expanded(
            child: Text(
              value,
              style: TextStyle(
                color: value == 'true' ? Colors.green : Colors.grey[600],
              ),
            ),
          ),
        ],
      ),
    );
  }

  // 显示输入对话框用于测试
  void _showOfferInputDialog(BuildContext context) {
    final TextEditingController _controller = TextEditingController();

    showDialog(
      context: context,
      builder: (context) => AlertDialog(
        title: Text('Input Remote Offer'),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              'Paste the remote offer SDP here:',
              style: TextStyle(fontSize: 14),
            ),
            SizedBox(height: 12),
            TextField(
              controller: _controller,
              maxLines: 12,
              decoration: InputDecoration(
                hintText: 'Paste remote offer SDP here...',
                border: OutlineInputBorder(),
                contentPadding: EdgeInsets.all(12),
              ),
              style: TextStyle(fontFamily: 'monospace', fontSize: 12),
            ),
          ],
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: Text('Cancel'),
          ),
          ElevatedButton(
            onPressed: () {
              if (_controller.text.trim().isNotEmpty) {

                Navigator.pop(context);
              }
            },
            child: Text('Accept Offer'),
            style: ElevatedButton.styleFrom(
              backgroundColor: Colors.blue,
              foregroundColor: Colors.white,
            ),
          ),
        ],
      ),
    );
  }

  // Show WebSocket dialog
  void _showWebSocketDialog(BuildContext context) {
    showDialog(
      context: context,
      builder: (BuildContext context) {
        return AlertDialog(
          title: Text('WebSocket Connection'),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                controller: _webSocketUrlController,
                decoration: InputDecoration(
                  labelText: 'WebSocket URL',
                  hintText: 'ws://192.168.50.35:8083',
                  border: OutlineInputBorder(),
                ),
              ),
              SizedBox(height: 16),
              Text(
                'Click connect to establish WebSocket connection and create WebRTC offer',
                style: TextStyle(fontSize: 12, color: Colors.grey),
              ),
            ],
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.of(context).pop(),
              child: Text('Cancel'),
            ),
            ElevatedButton(
              onPressed: () {
                Navigator.of(context).pop();
                _connectWebSocket();
              },
              child: Text('Connect'),
            ),
          ],
        );
      },
    );
  }
}

extension on RTCDataChannel {
  set onState(Null Function(RTCDataChannelState state) onState) {}
}