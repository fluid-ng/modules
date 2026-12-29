// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: GPL-2.0-only OR AGPL-3.0-or-later
package com.fluid_ng.convert;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.StandardProtocolFamily;
import java.net.UnixDomainSocketAddress;
import java.nio.ByteBuffer;
import java.nio.CharBuffer;
import java.nio.channels.SelectionKey;
import java.nio.channels.Selector;
import java.nio.channels.SocketChannel;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;

/**
 * Minimal HTTP/1.1 client over the fluid-ng-convert Unix socket.
 *
 * <p>The converter service (a Go daemon held by systemd) speaks plain HTTP on an {@code AF_UNIX}
 * socket. We send {@code POST /text} with the attachment bytes as the body and the file name in the
 * {@code X-Filename} header, and read back {@code text/plain; charset=utf-8}. The service decides the
 * document family from the leading bytes <em>and</em> the name's extension, so the extension must
 * survive transport; everything else in the name is cosmetic (it only reaches the service log).
 *
 * <p>No third-party code: {@code java.nio} AF_UNIX sockets (JDK 16+) and a hand-rolled request are
 * enough, and they keep the extension's class path down to the Zimbra jars.
 *
 * <p>Every call opens a fresh connection and sends {@code Connection: close}, so the service writes
 * the body and closes; we read to EOF. A single wall-clock deadline covers connect, write and read
 * together, because a wedged service must never pin an indexing thread for ever.
 */
final class ConvertClient {

    /** A non-2xx reply from the service, carrying the HTTP status so the caller can tell 415 apart. */
    static final class ServiceException extends IOException {
        private static final long serialVersionUID = 1L;
        final int status;
        ServiceException(int status, String message) {
            super(message);
            this.status = status;
        }
    }

    private final UnixDomainSocketAddress address;
    private final long deadlineMillis;
    private final long maxResponse;

    /**
     * @param socket         path of the service socket
     * @param deadlineMillis wall-clock budget for the whole exchange
     * @param maxResponse    bytes read from the reply before we stop (guards mailboxd against OOM)
     */
    ConvertClient(Path socket, long deadlineMillis, long maxResponse) {
        this.address = UnixDomainSocketAddress.of(socket);
        this.deadlineMillis = deadlineMillis;
        this.maxResponse = maxResponse;
    }

    /**
     * Extracts the indexable text of one attachment.
     *
     * @param filename the attachment name (its extension decides the family service-side)
     * @param data     the raw attachment bytes
     * @return the extracted UTF-8 text (never null)
     * @throws ServiceException if the service answered with a non-200 status
     * @throws IOException      on connect, I/O or deadline failure
     */
    String text(String filename, byte[] data) throws IOException {
        byte[] head = requestHead(filename, data.length);
        try (Selector selector = Selector.open();
             SocketChannel channel = SocketChannel.open(StandardProtocolFamily.UNIX)) {
            channel.configureBlocking(false);
            long deadline = System.nanoTime() + deadlineMillis * 1_000_000L;
            channel.register(selector, SelectionKey.OP_CONNECT);
            channel.connect(address);
            awaitConnect(channel, selector, deadline);

            write(channel, selector, deadline, ByteBuffer.wrap(head));
            write(channel, selector, deadline, ByteBuffer.wrap(data));
            byte[] raw = readToEnd(channel, selector, deadline);
            return parse(raw);
        }
    }

    // ---- request ----------------------------------------------------------------------------

    private static byte[] requestHead(String filename, int bodyLength) {
        StringBuilder sb = new StringBuilder(128);
        sb.append("POST /text HTTP/1.1\r\n");
        sb.append("Host: fluid-ng-convert\r\n");
        sb.append("X-Filename: ").append(encodeName(filename)).append("\r\n");
        sb.append("Content-Length: ").append(bodyLength).append("\r\n");
        sb.append("Connection: close\r\n");
        sb.append("\r\n");
        return sb.toString().getBytes(StandardCharsets.US_ASCII);
    }

    /**
     * Percent-encodes a file name to a clean ASCII header value. Unreserved characters (letters,
     * digits and {@code . _ - ~}) pass through, so the extension stays intact; everything else,
     * including spaces, controls and all non-ASCII, becomes {@code %XX} of its UTF-8 bytes. A null
     * or empty name yields {@code "attachment"} so the service still has an (extension-less) name.
     */
    static String encodeName(String name) {
        if (name == null || name.isEmpty()) {
            return "attachment";
        }
        byte[] bytes = name.getBytes(StandardCharsets.UTF_8);
        StringBuilder sb = new StringBuilder(bytes.length);
        for (byte b : bytes) {
            int c = b & 0xFF;
            boolean unreserved = (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
                    || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '~';
            if (unreserved) {
                sb.append((char) c);
            } else {
                sb.append('%');
                sb.append(Character.forDigit((c >> 4) & 0xF, 16));
                sb.append(Character.forDigit(c & 0xF, 16));
            }
        }
        return sb.toString();
    }

    // ---- response ---------------------------------------------------------------------------

    private String parse(byte[] raw) throws IOException {
        int sep = indexOfCrlfCrlf(raw);
        if (sep < 0) {
            throw new IOException("convert: truncated reply from service");
        }
        String head = new String(raw, 0, sep, StandardCharsets.ISO_8859_1);
        int status = statusCode(head);
        if (status != 200) {
            throw new ServiceException(status, "convert: service returned HTTP " + status);
        }
        int bodyStart = sep + 4;
        return decodeUtf8(raw, bodyStart, raw.length - bodyStart);
    }

    private static int statusCode(String head) throws IOException {
        int firstLineEnd = head.indexOf('\r');
        String line = firstLineEnd < 0 ? head : head.substring(0, firstLineEnd);
        String[] parts = line.split(" ", 3);
        if (parts.length < 2 || !parts[0].startsWith("HTTP/")) {
            throw new IOException("convert: unexpected status line: " + line);
        }
        try {
            return Integer.parseInt(parts[1]);
        } catch (NumberFormatException e) {
            throw new IOException("convert: unparsable status: " + line);
        }
    }

    private static String decodeUtf8(byte[] data, int offset, int length) {
        var decoder = StandardCharsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPLACE)
                .onUnmappableCharacter(CodingErrorAction.REPLACE);
        try {
            CharBuffer cb = decoder.decode(ByteBuffer.wrap(data, offset, length));
            return cb.toString();
        } catch (Exception e) {
            // REPLACE never throws, but stay defensive rather than fail the whole index pass.
            return new String(data, offset, length, StandardCharsets.UTF_8);
        }
    }

    private static int indexOfCrlfCrlf(byte[] b) {
        for (int i = 0; i + 3 < b.length; i++) {
            if (b[i] == '\r' && b[i + 1] == '\n' && b[i + 2] == '\r' && b[i + 3] == '\n') {
                return i;
            }
        }
        return -1;
    }

    // ---- non-blocking plumbing --------------------------------------------------------------

    private void awaitConnect(SocketChannel channel, Selector selector, long deadline)
            throws IOException {
        while (!channel.finishConnect()) {
            select(selector, deadline);
        }
    }

    private void write(SocketChannel channel, Selector selector, long deadline, ByteBuffer buffer)
            throws IOException {
        channel.register(selector, SelectionKey.OP_WRITE);
        while (buffer.hasRemaining()) {
            select(selector, deadline);
            channel.write(buffer);
        }
    }

    private byte[] readToEnd(SocketChannel channel, Selector selector, long deadline)
            throws IOException {
        channel.register(selector, SelectionKey.OP_READ);
        ByteArrayOutputStream out = new ByteArrayOutputStream(8192);
        ByteBuffer buffer = ByteBuffer.allocate(16384);
        while (true) {
            select(selector, deadline);
            buffer.clear();
            int n = channel.read(buffer);
            if (n < 0) {
                return out.toByteArray();
            }
            if (n > 0) {
                out.write(buffer.array(), 0, n);
                if (out.size() > maxResponse) {
                    throw new IOException("convert: reply over " + maxResponse + " bytes");
                }
            }
        }
    }

    /** Blocks until a registered channel is ready or the shared deadline passes. */
    private void select(Selector selector, long deadline) throws IOException {
        long remaining = (deadline - System.nanoTime()) / 1_000_000L;
        if (remaining <= 0) {
            throw new IOException("convert: service deadline exceeded");
        }
        selector.selectedKeys().clear();
        int ready = selector.select(remaining);
        if (ready == 0 && (deadline - System.nanoTime()) <= 0) {
            throw new IOException("convert: service deadline exceeded");
        }
    }
}
