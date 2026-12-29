// Copyright (C) 2026 Christophe BAILLON <cb@eyona.com> and <dev@fluid-ng.com>
// SPDX-License-Identifier: GPL-2.0-only OR AGPL-3.0-or-later
package com.eyona.zcsng.convert;

/**
 * The index handler under its former name, kept for the mailbox servers that share one LDAP.
 *
 * <p>{@code zimbraMimeHandlerClass} names the handler in LDAP, and every mailbox server reads that same
 * value. A server that has not been updated yet only has its handler under this name, so LDAP keeps
 * naming {@code com.eyona.zcsng.convert.ConvertMimeHandler} for now. On an updated server this class
 * resolves that name to {@link com.fluid_ng.convert.ConvertMimeHandler}. It goes once LDAP names the new
 * class and no server without it is accepted any more.
 */
public class ConvertMimeHandler extends com.fluid_ng.convert.ConvertMimeHandler {
}
