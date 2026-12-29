// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: GPL-2.0-only OR AGPL-3.0-or-later
package com.fluid_ng.convert;

import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Path;
import java.util.Map;

import javax.activation.DataSource;

import org.apache.lucene.document.Document;

import com.zimbra.common.util.ByteUtil;
import com.zimbra.common.util.ZimbraLog;
import com.zimbra.cs.convert.AttachmentInfo;
import com.zimbra.cs.convert.ConversionException;
import com.zimbra.cs.mime.MimeHandler;
import com.zimbra.cs.mime.MimeHandlerException;

/**
 * Indexes the text of office and PDF attachments through the fluid-ng-convert service.
 *
 * <p>Zimbra maps the document content types to this handler in LDAP. For each matching part Zimbra
 * calls {@link #getContentImpl()}; we hand the bytes to the local converter over its Unix socket and
 * return the extracted text for Lucene. We do <em>not</em> convert to HTML for the Classic reader
 * ({@link #doConversion()} is false): the modern webmail renders a PDF preview through the same
 * service's {@code /pdf} endpoint, so there is nothing for the server to inline.
 *
 * <p>This handler is deliberately forgiving. Any failure — the service down, a disguised file, a
 * document too large, a timeout — yields empty text and a log line, never an exception, so one bad
 * attachment never fails indexing of the whole message. A later reindex recovers the text once the
 * cause is gone.
 */
public class ConvertMimeHandler extends MimeHandler {

    /** Service socket, held by systemd (see fluid-ng-convert.socket). */
    private static final Path SOCKET = Path.of("/run/fluid-ng-convert/convert.sock");

    /** Largest attachment we send; matches the service's own cap, so a bigger one is skipped here. */
    private static final long MAX_INPUT = 50L << 20;

    /** Upper bound on the reply we read back, as an out-of-memory guard for mailboxd. */
    private static final long MAX_RESPONSE = 64L << 20;

    /** Whole-exchange budget. The service caps one document at 45 s; this leaves room for the queue. */
    private static final long DEADLINE_MILLIS = 90_000L;

    private static final ConvertClient CLIENT = new ConvertClient(SOCKET, DEADLINE_MILLIS, MAX_RESPONSE);

    /**
     * Fallback extension by content type, for the rare part with no usable file-name extension. The
     * service decides the family from the name's extension (cross-checked against the magic bytes),
     * so without one it would refuse the part. Keys match the content types registered in LDAP;
     * values are extensions the service accepts.
     */
    private static final Map<String, String> EXT_BY_TYPE = Map.ofEntries(
            Map.entry("application/pdf", "pdf"),
            Map.entry("application/msword", "doc"),
            Map.entry("application/vnd.ms-excel", "xls"),
            Map.entry("application/vnd.ms-powerpoint", "ppt"),
            Map.entry("application/vnd.openxmlformats-officedocument.wordprocessingml.document", "docx"),
            Map.entry("application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "xlsx"),
            Map.entry("application/vnd.openxmlformats-officedocument.presentationml.presentation", "pptx"),
            Map.entry("application/vnd.oasis.opendocument.text", "odt"),
            Map.entry("application/vnd.oasis.opendocument.spreadsheet", "ods"),
            Map.entry("application/vnd.oasis.opendocument.presentation", "odp"),
            Map.entry("application/vnd.oasis.opendocument.text-template", "ott"),
            Map.entry("application/vnd.oasis.opendocument.spreadsheet-template", "ots"),
            Map.entry("application/vnd.oasis.opendocument.presentation-template", "otp"),
            Map.entry("application/rtf", "rtf"),
            Map.entry("text/rtf", "rtf"));

    @Override
    protected boolean runsExternally() {
        // The conversion happens in a separate process, so the server folds our text into the
        // top-level body only when attachment indexing is on (same contract as the stock handlers).
        return true;
    }

    @Override
    protected void addFields(Document doc) {
        // No extra Lucene fields: the extracted text is added by the base class from getContent().
    }

    @Override
    protected String getContentImpl() throws MimeHandlerException {
        DataSource source = getDataSource();
        if (source == null) {
            return "";
        }
        byte[] data;
        try (InputStream is = source.getInputStream()) {
            data = ByteUtil.getContent(is, -1, MAX_INPUT);
        } catch (IOException e) {
            // Too large (over MAX_INPUT) or unreadable: skip the text, keep indexing the message.
            ZimbraLog.index.debug("fluid-ng-convert: attachment %s not read for indexing: %s",
                    getFilename(), e.getMessage());
            return "";
        }
        if (data.length == 0) {
            return "";
        }
        try {
            return CLIENT.text(nameForService(), data);
        } catch (ConvertClient.ServiceException e) {
            if (e.status == 415) {
                // The service does not recognise this part (or the bytes belie the name). Not an
                // error: index the message without this attachment's text.
                ZimbraLog.index.debug("fluid-ng-convert: unsupported attachment %s (%s)",
                        getFilename(), getContentType());
            } else {
                ZimbraLog.index.warn("fluid-ng-convert: service HTTP %d for %s; text not indexed",
                        e.status, getFilename());
            }
            return "";
        } catch (IOException e) {
            ZimbraLog.index.warn("fluid-ng-convert: service unreachable for %s (%s); text not indexed",
                    getFilename(), e.getMessage());
            return "";
        }
    }

    /**
     * A name whose extension the service can key on. Usually the real file name; if that carries no
     * extension, a synthetic {@code attachment.<ext>} derived from the content type.
     */
    private String nameForService() {
        String name = getFilename();
        if (name != null && name.lastIndexOf('.') > 0 && !name.endsWith(".")) {
            return name;
        }
        String type = getContentType();
        if (type != null) {
            int semi = type.indexOf(';');
            if (semi >= 0) {
                type = type.substring(0, semi);
            }
            String ext = EXT_BY_TYPE.get(type.trim().toLowerCase());
            if (ext != null) {
                return "attachment." + ext;
            }
        }
        return name == null ? "attachment" : name;
    }

    @Override
    public boolean doConversion() {
        // We never render the attachment to HTML for the server; the original is handed to the
        // browser, and the modern webmail fetches a PDF preview from the service itself.
        return false;
    }

    @Override
    public String convert(AttachmentInfo doc, String urlPart) throws ConversionException {
        // Unreachable while doConversion() is false; present only to satisfy the abstract contract.
        throw new ConversionException("fluid-ng-convert does not provide HTML conversion");
    }
}
