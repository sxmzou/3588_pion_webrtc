#include <iostream>
#include <string>
#include <cstring>
#include <unistd.h>
#include <sys/un.h>
#include <sys/socket.h>
#include <chrono>
#include <thread>
#include <atomic>

class UDSClient {
private:
    int sock_fd;
    std::string socket_path;
    std::string client_socket_path;   // 客户端自己的 socket 地址
    std::atomic<bool> running;
    struct sockaddr_un server_addr;
    struct sockaddr_un client_addr;   // 客户端自己的地址结构

public:
    UDSClient(const std::string& path) : socket_path(path), sock_fd(-1), running(false) {
        // 生成唯一的客户端 socket 路径 (基于进程 ID)
        client_socket_path = "/tmp/webrtc_uds_client_" + std::to_string(getpid()) + ".sock";
    }

    ~UDSClient() {
        disconnect();
    }

    bool connect() {
        // 创建 Unix Domain Socket
        sock_fd = socket(AF_UNIX, SOCK_DGRAM, 0);
        if (sock_fd == -1) {
            std::cerr << "Failed to create socket: " << strerror(errno) << std::endl;
            return false;
        }

        // 清理可能存在的旧客户端 socket 文件
        unlink(client_socket_path.c_str());

        // 绑定客户端自己的地址（重要：这样服务端才能知道发送者是谁）
        memset(&client_addr, 0, sizeof(client_addr));
        client_addr.sun_family = AF_UNIX;
        strncpy(client_addr.sun_path, client_socket_path.c_str(), sizeof(client_addr.sun_path) - 1);

        if (bind(sock_fd, (struct sockaddr*)&client_addr, sizeof(client_addr)) == -1) {
            std::cerr << "Failed to bind client socket: " << strerror(errno) << std::endl;
            close(sock_fd);
            sock_fd = -1;
            return false;
        }

        // 设置服务器地址
        memset(&server_addr, 0, sizeof(server_addr));
        server_addr.sun_family = AF_UNIX;
        strncpy(server_addr.sun_path, socket_path.c_str(), sizeof(server_addr.sun_path) - 1);

        std::cout << "UDS Client initialized, bound to: " << client_socket_path << std::endl;
        std::cout << "Ready to send to server: " << socket_path << std::endl;
        return true;
    }

    void disconnect() {
        running = false;
        if (sock_fd != -1) {
            close(sock_fd);
            sock_fd = -1;
        }
        // 清理客户端 socket 文件
        unlink(client_socket_path.c_str());
    }

    bool send_message(const std::string& message) {
        if (sock_fd == -1) {
            std::cerr << "Socket not initialized" << std::endl;
            return false;
        }

        ssize_t sent = sendto(sock_fd, message.c_str(), message.length(), 0,
                             (struct sockaddr*)&server_addr, sizeof(server_addr));

        if (sent == -1) {
            std::cerr << "Failed to send message: " << strerror(errno) << std::endl;
            return false;
        }

        std::cout << "Sent: " << message << std::endl;
        return true;
    }

    void receive_loop() {
        running = true;
        char buffer[4096];

        while (running) {
            fd_set read_fds;
            FD_ZERO(&read_fds);
            FD_SET(sock_fd, &read_fds);

            struct timeval timeout;
            timeout.tv_sec = 1;  // 1秒超时
            timeout.tv_usec = 0;

            int activity = select(sock_fd + 1, &read_fds, NULL, NULL, &timeout);

            if (activity < 0) {
                if (errno != EINTR) {
                    std::cerr << "Select error: " << strerror(errno) << std::endl;
                    break;
                }
                continue;
            }

            if (activity == 0) {
                // 超时，继续循环
                continue;
            }

            if (FD_ISSET(sock_fd, &read_fds)) {
                ssize_t received = recvfrom(sock_fd, buffer, sizeof(buffer) - 1, 0, NULL, NULL);

                if (received > 0) {
                    buffer[received] = '\0';
                    std::cout << "\nReceived from server: " << buffer << std::endl;
                    std::cout << "Enter message (or 'quit' to exit): ";
                    std::cout.flush();
                } else if (received == -1) {
                    if (errno != EAGAIN && errno != EWOULDBLOCK) {
                        std::cerr << "Receive error: " << strerror(errno) << std::endl;
                        break;
                    }
                }
            }
        }
    }

    void interactive_mode() {
        // 启动接收线程
        std::thread recv_thread(&UDSClient::receive_loop, this);

        std::string input;
        std::cout << "UDS Client Interactive Mode" << std::endl;
        std::cout << "Enter message to send (or 'quit' to exit, 'auto' for auto-send): ";
        std::cout.flush();

        while (std::getline(std::cin, input)) {
            if (input == "quit") {
                break;
            } else if (input == "auto") {
                auto_send_mode();
                std::cout << "Enter message (or 'quit' to exit): ";
                std::cout.flush();
            } else if (!input.empty()) {
                send_message(input);
                std::cout << "Enter message (or 'quit' to exit): ";
                std::cout.flush();
            }
        }

        running = false;
        if (recv_thread.joinable()) {
            recv_thread.join();
        }
    }

    void auto_send_mode() {
        std::cout << "\nAuto-send mode started (sending message every 2 seconds)..." << std::endl;
        std::cout << "Press Enter to stop auto-send mode" << std::endl;

        std::atomic<bool> auto_running(true);

        // 启动自动发送线程
        std::thread auto_thread([&]() {
            int count = 1;
            while (auto_running && running) {
                std::string message = "Auto message #" + std::to_string(count) +
                                     " at " + std::to_string(time(nullptr));
                send_message(message);
                count++;
                std::this_thread::sleep_for(std::chrono::seconds(2));
            }
        });

        // 等待用户按 Enter 停止
        std::cin.ignore();
        std::cin.get();

        auto_running = false;
        if (auto_thread.joinable()) {
            auto_thread.join();
        }

        std::cout << "\nAuto-send mode stopped." << std::endl;
    }
};

int main(int argc, char* argv[]) {
    std::string socket_path = "/tmp/webrtc_uds.sock";

    if (argc > 1) {
        socket_path = argv[1];
    }

    UDSClient client(socket_path);

    if (!client.connect()) {
        std::cerr << "Failed to initialize client" << std::endl;
        return 1;
    }

    std::cout << "\n=== UDS Client Connected ===" << std::endl;
    std::cout << "Commands:" << std::endl;
    std::cout << "  'quit' - Exit the client" << std::endl;
    std::cout << "  'auto' - Toggle auto-send mode (sends message every 2 seconds)" << std::endl;
    std::cout << "  Any other text - Send as message to server" << std::endl;
    std::cout << "\nServer will send automatic messages every 5 seconds" << std::endl;
    std::cout << "Server will also ACK every message you send" << std::endl;
    std::cout << "==============================\n" << std::endl;

    client.interactive_mode();

    std::cout << "Client disconnected" << std::endl;
    return 0;
}