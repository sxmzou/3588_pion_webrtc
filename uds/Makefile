# Makefile for UDS Client

CXX = g++
CXXFLAGS = -std=c++11 -Wall -Wextra -O2
TARGET = uds_client
SOURCE = uds_client.cpp

# Default target
all: $(TARGET)

# Build the UDS client
$(TARGET): $(SOURCE)
	$(CXX) $(CXXFLAGS) -o $(TARGET) $(SOURCE)

# Clean build artifacts
clean:
	rm -f $(TARGET)

# Install (optional)
install: $(TARGET)
	cp $(TARGET) /usr/local/bin/

# Uninstall (optional)
uninstall:
	rm -f /usr/local/bin/$(TARGET)

# Run the client
run: $(TARGET)
	./$(TARGET)

# Help
help:
	@echo "Available targets:"
	@echo "  all      - Build the UDS client"
	@echo "  clean    - Remove build artifacts"
	@echo "  install  - Install to /usr/local/bin"
	@echo "  run      - Build and run the client"
	@echo "  help     - Show this help message"