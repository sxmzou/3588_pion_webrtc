// SPDX-FileCopyrightText: 2023 The Pion community <https://pion.ly>
// SPDX-License-Identifier: MIT

package nack

import "github.com/pion/interceptor/internal/rtpbuffer"

// ErrInvalidSize 错误在 newReceiveLog 或 newRTPBuffer 函数中，
// 当提供了不正确的缓冲区大小时返回。
// 这通常意味着缓冲区大小超出了允许的范围（通常是 0-65535）
var ErrInvalidSize = rtpbuffer.ErrInvalidSize
