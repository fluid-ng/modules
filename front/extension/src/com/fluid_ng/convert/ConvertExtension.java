// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: GPL-2.0-only OR AGPL-3.0-or-later
package com.fluid_ng.convert;

import java.nio.file.Files;
import java.nio.file.Path;

import com.zimbra.common.util.ZimbraLog;
import com.zimbra.cs.extension.ZimbraExtension;

/**
 * Registers the fluid-ng-convert extension with mailboxd.
 *
 * <p>Zimbra discovers this class from the jar manifest ({@code Zimbra-Extension-Class}) and loads it
 * under its own class loader. Its main job is to name the extension: the LDAP MIME configuration
 * points {@code zimbraMimeHandlerExtension} at this name, and {@code ExtensionUtil.loadClass(name,
 * ...)} then resolves {@link ConvertMimeHandler} through this extension's class loader.
 *
 * <p>On {@link #init()} it also drops a small marker file holding the mailboxd JVM's PID, and removes
 * it on {@link #destroy()}. That gives {@code fluid-ng-convert-config status} a proof the extension is
 * loaded in the <em>current</em> mailboxd that does not depend on reading mailbox.log (which rotates):
 * the config compares the marked PID with the live mailboxd PID. The marker is best-effort — a write
 * failure is logged and never disables the extension; at worst the status probe reports "not loaded".
 */
public class ConvertExtension implements ZimbraExtension {

    /** The extension name; must match {@code zimbraMimeHandlerExtension} in LDAP. */
    public static final String NAME = "fluid-ng-convert";

    /** Proof-of-load marker read by fluid-ng-convert-config; its content is the mailboxd JVM PID. */
    private static final Path MARKER = Path.of("/opt/zimbra/log/fluid-ng-convert.loaded");

    @Override
    public String getName() {
        return NAME;
    }

    @Override
    public void init() {
        // No service to start (the converter runs as a separate daemon). Record that this mailboxd
        // JVM loaded the extension, keyed by its own PID so a rotated log cannot hide it.
        try {
            long pid = ProcessHandle.current().pid();
            Files.writeString(MARKER, Long.toString(pid) + "\n");
        } catch (Throwable t) {
            ZimbraLog.extensions.warn("fluid-ng-convert: could not write load marker %s: %s",
                    MARKER, t.getMessage());
        }
    }

    @Override
    public void destroy() {
        try {
            Files.deleteIfExists(MARKER);
        } catch (Throwable t) {
            ZimbraLog.extensions.debug("fluid-ng-convert: could not remove load marker %s: %s",
                    MARKER, t.getMessage());
        }
    }
}
