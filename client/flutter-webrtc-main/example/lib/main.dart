import 'package:flutter/material.dart';
import 'src/video_receiver_only.dart';

void main() {
  runApp(VideoReceiverApp());
}

class VideoReceiverApp extends StatelessWidget {
  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'WebRTC Video Receiver Only',
      theme: ThemeData(
        primarySwatch: Colors.red,
        visualDensity: VisualDensity.adaptivePlatformDensity,
        useMaterial3: true,
      ),
      home: VideoReceiverOnly(),
      debugShowCheckedModeBanner: false,
    );
  }
}