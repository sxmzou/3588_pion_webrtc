# 动态码率 GStreamer 插件 (UDS版本)


## 依赖安装
```bash
# GStreamer依赖
sudo apt install libgstreamer1.0-dev libgstreamer-plugins-base1.0-dev \
                 libgstreamer-plugins-good1.0-dev gstreamer1.0-plugins-good \
                 gstreamer1.0-plugins-bad gstreamer1.0-libav

```

## 编译

### 编译C程序
```bash
gcc -o dynamic_bitrate dynamic_bitrate.c $(pkg-config --cflags --libs gstreamer-1.0 gstreamer-video-1.0) -lpthread
mpp 版本编译
# MPP版本编译
gcc -Wall -g -pthread $(pkg-config --cflags gstreamer-1.0 gstreamer-app-1.0) -o dynamic_bitrate_mpp dynamic_bitrate_mpp.c $(pkg-config --libs gstreamer-1.0)
### 3588加入mpp组
```
步骤 1：创建 mpp 用户组（如果不存在）
sudo groupadd -f mpp
sudo usermod -aG mpp $USER
步骤 2：创建 udev 规则文件
创建文件 /etc/udev/rules.d/99-rockchip-mpp.rules：
sudo tee /etc/udev/rules.d/99-rockchip-mpp.rules <<EOF
# Rockchip MPP and RGA device permissions
KERNEL=="mpp_service", GROUP="mpp", MODE="0660"
KERNEL=="rkvdec",     GROUP="mpp", MODE="0660"
KERNEL=="vpu",        GROUP="mpp", MODE="0660"
KERNEL=="iep",        GROUP="mpp", MODE="0660"
KERNEL=="rga",        GROUP="mpp", MODE="0660"
KERNEL=="rga2",       GROUP="mpp", MODE="0660"
EOF
步骤 3：重载 udev 规则并触发权限更新
sudo udevadm control --reload-rules
sudo udevadm trigger
```
## 等效的 GStreamer 命令
原始版本实现以下命令功能（新版本改为UDS通信）：
```bash
gst x264
gst-launch-1.0 -q \
    v4l2src device=/dev/video2 ! \
    video/x-raw,format=YUY2,width=640,height=480,framerate=30/1 ! \
    videoconvert ! \
    video/x-raw,format=I420 ! \
    x264enc option-string="repeat-headers=1" bitrate=700 pass=cbr key-int-max=30 speed-preset=ultrafast tune=zerolatency ! \
    h264parse ! \
    video/x-h264,stream-format=byte-stream ! \
    fdsink fd=1 sync=false
gst vappi:
gst-launch-1.0 -q v4l2src device=/dev/video2 ! video/x-raw,format=YUY2,width=640,height=480,framerate=30/1 ! videoconvert ! vaapih264enc rate-control=cbr bitrate=300 keyframe-period=30 quality-level=7 max-qp=51 tune=low-power max-bframes=0 ! h264parse ! video/x-h264,stream-format=byte-stream ! fdsink fd=1 sync=false
gst mpp
sudo gst-launch-1.0 v4l2src device=/dev/video1  !  video/x-raw,format=YUY2,width=640,height=480,framerate=30/1 !  mpph264enc rc-mode=cbr     bps=700 gop=30    qp-init=50     header-mode=first-frame     sei-mode=disable ! queue ! h264parse ! rtspclientsink location=rtsp://127.0.0.1:8554/live
ffmpeg mpp
// ffmpeg -hide_banner -fflags nobuffer -flags low_delay -strict experimental -f v4l2 -input_format yuyv422 -video_size 640x480 -framerate 30 -i /dev/video1 -c:v h264_rkmpp -rc_mode CQP -qp_init 20 -qp_max 30 -qp_min 10 -g 30 -f h264 -bsf:v h264_mp4toannexb -

```

```

```