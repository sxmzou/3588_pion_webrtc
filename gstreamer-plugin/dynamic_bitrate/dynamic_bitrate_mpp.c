#include <gst/gst.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <pthread.h>

GstElement *pipeline, *encoder, *v4l2src;
GMainLoop *loop;
GMutex mutex;

// 配置参数
char *current_device_path = NULL; // 当前使用的视频设备路径
char *camera_device1 = NULL;      // 相机1设备路径
char *camera_device2 = NULL;      // 相机2设备路径
guint initial_bitrate = 700;      // 初始码率 (kbps)
gint frame_width = 640;           // 视频宽度
gint frame_height = 480;          // 视频高度
gint frame_rate_num = 30;         // 帧率分子
gint frame_rate_den = 1;          // 帧率分母

// MPP 编码器参数
guint qp_init = 25;  // 初始QP值
guint qp_min = 10;   // 最小QP值
guint qp_max = 40;   // 最大QP值
guint gop_size = 30; // GOP大小

// 函数声明
static int recreate_pipeline(void);

// 从 stdin 读取控制命令的线程
void *stdin_thread_func(void *data)
{
    char input[256];
    while (1)
    {
        // 使用 stderr 输出提示，避免干扰视频流
        if (!fgets(input, sizeof(input), stdin))
            break;

        // 去除换行符
        input[strcspn(input, "\n")] = 0;
        if (strlen(input) == 0)
            continue;

        // 处理命令
        if (input[0] == 'B' && input[1] == ':')
        {
            // B:数字 - 设置码率
            long bitrate_kbps = strtol(input + 2, NULL, 10);
            if (bitrate_kbps > 0)
            {
                g_mutex_lock(&mutex);
                if (encoder)
                {
                    guint new_bps = (guint)(bitrate_kbps * 1000);
                    guint current_bps = 0;

                    // 先读取当前值（用于对比）
                    g_object_get(encoder, "bps", &current_bps, NULL);

                    // 设置新码率
                    g_object_set(encoder, "bps", new_bps, NULL);

                    // 立即读取新值验证
                    g_object_get(encoder, "bps", &current_bps, NULL);

                    if (current_bps == new_bps)
                    {
                        fprintf(stderr, "[INFO] current_bps %ld new_bps %ld Bitrate changed to %ld  kbps (success)\n", current_bps, new_bps, bitrate_kbps);
                    }
                    else
                    {
                        fprintf(stderr, "[WARNING] Bitrate set to %ld kbps, but encoder reports %u bps\n",
                                bitrate_kbps, current_bps);
                    }
                }
                g_mutex_unlock(&mutex);
            }
            else
            {
                fprintf(stderr, "[ERROR] Invalid bitrate\n");
            }
        }
        else if (input[0] == 'D' && input[1] == ':')
        {
            // D:/dev/videoX - 切换相机
            char *device_path = input + 2;
            char *new_device_path = NULL;

            // 分配内存并复制新的设备路径
            new_device_path = malloc(strlen(device_path) + 1);
            if (!new_device_path)
            {
                fprintf(stderr, "[ERROR] Memory allocation failed\n");
                continue;
            }
            strcpy(new_device_path, device_path);

            g_mutex_lock(&mutex);
            // 释放旧的设备路径内存
            if (current_device_path)
            {
                free(current_device_path);
            }

            // 更新设备路径
            current_device_path = new_device_path;

            // 重新创建pipeline以切换视频源
            if (recreate_pipeline() == 0)
            {
                fprintf(stderr, "[INFO] Camera switched to %s\n", current_device_path);
            }
            else
            {
                fprintf(stderr, "[ERROR] Failed to switch camera to %s\n", current_device_path);
                // 恢复到默认设备
                free(current_device_path);
                current_device_path = strdup(camera_device1);
                recreate_pipeline();
            }
            g_mutex_unlock(&mutex);
        }
    }
    return NULL;
}

// 总线消息回调（用于检测 EOS 或错误）
static gboolean bus_call(GstBus *bus, GstMessage *msg, gpointer data)
{
    GMainLoop *loop = (GMainLoop *)data;

    switch (GST_MESSAGE_TYPE(msg))
    {
    case GST_MESSAGE_EOS:
        fprintf(stderr, "End of stream\n");
        g_main_loop_quit(loop);
        break;
    case GST_MESSAGE_ERROR:
    {
        gchar *debug;
        GError *error;
        gst_message_parse_error(msg, &error, &debug);
        fprintf(stderr, "Error: %s\n", error->message);
        g_error_free(error);
        g_free(debug);
        g_main_loop_quit(loop);
        break;
    }
    default:
        break;
    }
    return TRUE;
}

// 重新创建pipeline以切换视频源
static int recreate_pipeline(void)
{
    GstStateChangeReturn ret;

    // 先停止并清理旧的pipeline
    if (pipeline)
    {
        gst_element_set_state(pipeline, GST_STATE_NULL);
        gst_object_unref(GST_OBJECT(pipeline));
        pipeline = NULL;
        v4l2src = NULL;
        encoder = NULL;
    }

    // 创建新的 pipeline 元素
    pipeline = gst_pipeline_new("dynamic-bitrate-mpp-pipeline");
    v4l2src = gst_element_factory_make("v4l2src", "source");
    GstElement *capsfilter = gst_element_factory_make("capsfilter", "caps");
    GstElement *videoconvert = gst_element_factory_make("videoconvert", "convert");
    GstElement *nv12_capsfilter = gst_element_factory_make("capsfilter", "nv12_caps");
    encoder = gst_element_factory_make("mpph264enc", "encoder");
    GstElement *h264parse = gst_element_factory_make("h264parse", "parser");
    GstElement *fdsink = gst_element_factory_make("fdsink", "sink");

    if (!pipeline || !v4l2src || !capsfilter || !videoconvert || !nv12_capsfilter ||
        !encoder || !h264parse || !fdsink)
    {
        fprintf(stderr, "Failed to create elements. MPP encoder may not be available.\n");
        if (pipeline)
            gst_object_unref(pipeline);
        return -1;
    }

    // 设置摄像头设备路径
    if (current_device_path)
    {
        g_object_set(v4l2src, "device", current_device_path, NULL);
    }

    // 设置摄像头输出 caps：YUY2格式
    GstCaps *caps = gst_caps_new_simple("video/x-raw",
                                        "format", G_TYPE_STRING, "YUY2",
                                        "width", G_TYPE_INT, frame_width,
                                        "height", G_TYPE_INT, frame_height,
                                        "framerate", GST_TYPE_FRACTION, frame_rate_num, frame_rate_den,
                                        NULL);
    g_object_set(capsfilter, "caps", caps, NULL);
    gst_caps_unref(caps);

    // 设置MPP编码器输入 caps：NV12格式
    GstCaps *nv12_caps = gst_caps_new_simple("video/x-raw",
                                             "format", G_TYPE_STRING, "NV12",
                                             NULL);
    g_object_set(nv12_capsfilter, "caps", nv12_caps, NULL);
    gst_caps_unref(nv12_caps);

    // 配置 MPP H.264 编码器
    g_object_set(encoder,
                 "rc-mode", 1,                           // CBR = 1 (from Enum: (1): cbr)
                 "bps", (guint)(initial_bitrate * 1000), // bps 是 guint，单位 bps
                 "gop", gop_size,                        // int
                 "qp-init", qp_init,                     // guint, 0~51
                 "qp-min", qp_min,                       // guint, 0 = default
                 "qp-max", qp_max,                       // guint, 0 = default
                 "level", 30,                            // Enum value for Level 3.0
                 "header-mode", 1,                       // (1): each-idr
                 "profile", 66,                          // (66): baseline
                 "sei-mode", 0,                          // (0): disable
                 NULL);

    // 配置 fdsink 输出到 stdout
    g_object_set(fdsink, "fd", 1, "sync", FALSE, NULL);

    // 链接 pipeline
    gst_bin_add_many(GST_BIN(pipeline),
                     v4l2src, capsfilter, videoconvert, nv12_capsfilter,
                     encoder, h264parse, fdsink, NULL);

    // 链接各个元素
    if (!gst_element_link_many(v4l2src, capsfilter, videoconvert, nv12_capsfilter, encoder, h264parse, NULL))
    {
        fprintf(stderr, "Elements could not be linked.\n");
        gst_object_unref(pipeline);
        return -1;
    }

    // 设置 h264parse 输出格式为 byte-stream 并连接到 sink
    GstCaps *h264_caps = gst_caps_new_simple("video/x-h264",
                                             "stream-format", G_TYPE_STRING, "byte-stream",
                                             NULL);
    if (!gst_element_link_filtered(h264parse, fdsink, h264_caps))
    {
        fprintf(stderr, "Could not link h264parse to fdsink\n");
        gst_caps_unref(h264_caps);
        gst_object_unref(pipeline);
        return -1;
    }
    gst_caps_unref(h264_caps);

    // 启动 pipeline
    ret = gst_element_set_state(pipeline, GST_STATE_PLAYING);
    if (ret == GST_STATE_CHANGE_FAILURE)
    {
        fprintf(stderr, "Failed to start pipeline after device switch\n");
        gst_object_unref(pipeline);
        return -1;
    }

    return 0;
}

// 打印使用帮助
static void print_usage(const char *program_name)
{
    printf("Usage: %s <initial_bitrate> <camera1> <camera2> [width] [height] [frame_rate] [qp_init] [qp_min] [qp_max]\n", program_name);
}

int main(int argc, char *argv[])
{
    GstBus *bus;
  
    // 初始化 GStreamer
    gst_init(&argc, &argv);
    g_mutex_init(&mutex);

    // 检查命令行参数
    if (argc < 4 || argc > 11)
    {
        fprintf(stderr, "[ERROR] Invalid number of arguments\n");
        print_usage(argv[0]);
        return -1;
    }

    // 解析必需参数
    initial_bitrate = atoi(argv[1]);
    camera_device1 = argv[2];
    camera_device2 = argv[3];

    // 解析可选参数
    if (argc >= 5)
    {
        frame_width = atoi(argv[4]);
    }
    if (argc >= 6)
    {
        frame_height = atoi(argv[5]);
    }
    if (argc >= 7)
    {
        frame_rate_num = atoi(argv[6]);
        frame_rate_den = 1;
    }
    if (argc >= 8)
    {
        qp_init = atoi(argv[7]);
    }
    if (argc >= 9)
    {
        qp_min = atoi(argv[8]);
    }
    if (argc >= 10)
    {
        qp_max = atoi(argv[9]);
    }

    // 设置 GOP 大小为帧率值（1秒一个I帧）
    gop_size = frame_rate_num / frame_rate_den;

    // 设置当前使用第一个相机
    current_device_path = strdup(camera_device1);

    // 检查设备是否存在
    if (access(current_device_path, F_OK) != 0)
    {
        fprintf(stderr, "ERROR: Camera device %s does not exist!\n", current_device_path);
        return -1;
    }

    // 创建初始pipeline
    if (recreate_pipeline() < 0)
    {
        fprintf(stderr, "Failed to create initial pipeline\n");
        return -1;
    }

    // 进入主循环
    loop = g_main_loop_new(NULL, FALSE);

    // 设置总线监听
    bus = gst_pipeline_get_bus(GST_PIPELINE(pipeline));
    gst_bus_add_watch(bus, bus_call, loop);
    gst_object_unref(bus);

    // 启动stdin通信线程
    pthread_t stdin_thread;
    pthread_create(&stdin_thread, NULL, stdin_thread_func, NULL);

    fprintf(stderr, "Dynamic bitrate MPP pipeline is running.\n");
    fprintf(stderr, "H.264 stream output to stdout.\n");
    fprintf(stderr, "Control commands from stdin.\n");
    fprintf(stderr, "Initial settings: %dx%d@%dfps, %dkbps, QP=%d/%d/%d\n",
            frame_width, frame_height, frame_rate_num / frame_rate_den,
            initial_bitrate, qp_init, qp_min, qp_max);
    g_main_loop_run(loop);

    // 清理
    pthread_cancel(stdin_thread);
    pthread_join(stdin_thread, NULL);

    gst_element_set_state(pipeline, GST_STATE_NULL);
    gst_object_unref(GST_OBJECT(pipeline));
    g_main_loop_unref(loop);

    // 清理设备路径内存
    if (current_device_path)
    {
        free(current_device_path);
    }

    g_mutex_clear(&mutex);

    return 0;
}