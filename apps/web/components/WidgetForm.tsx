"use client";

import { FormEvent, useEffect, useId, useRef, useState } from "react";
import QRCode from "qrcode";
import {
  AlertTriangle,
  ArrowLeft,
  CheckCircle,
  Copy,
  CreditCard,
  ExternalLink,
  Loader2,
  Send,
  Wallet,
} from "lucide-react";
import { API_URL, checkInvoice, createInvoice } from "@/lib/api";
import type { InvoiceResponse } from "@/lib/types";
import { attemptWebLnPayment, hasWebLnProvider } from "@/lib/webln";
import { PrimaryButton } from "./PrimaryButton";
import { StatusBadge } from "./StatusBadge";

type WidgetFormProps = {
  formId: string;
};

type WebLnState = "idle" | "paying" | "sent" | "unavailable" | "fallback";

export function WidgetForm({ formId }: WidgetFormProps) {
  const fieldPrefix = useId();
  const nameId = `${fieldPrefix}-name`;
  const emailId = `${fieldPrefix}-email`;
  const messageId = `${fieldPrefix}-message`;
  const messageHintId = `${fieldPrefix}-message-hint`;
  const invoiceInputId = `${fieldPrefix}-invoice`;

  const [senderName, setSenderName] = useState("");
  const [senderEmail, setSenderEmail] = useState("");
  const [message, setMessage] = useState("");
  const [invoice, setInvoice] = useState<InvoiceResponse | null>(null);
  const [qrDataUrl, setQrDataUrl] = useState("");
  const [status, setStatus] = useState<"idle" | "creating" | "pending" | "paid" | "failed">("idle");
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);
  const [copyMessage, setCopyMessage] = useState("");
  const [weblnAvailable, setWeblnAvailable] = useState(false);
  const [weblnState, setWeblnState] = useState<WebLnState>("idle");
  const [weblnNotice, setWeblnNotice] = useState("");

  const isMock = process.env.NEXT_PUBLIC_LN_MODE === "mock";
  const pollingRef = useRef<NodeJS.Timeout | null>(null);

  useEffect(() => {
    setWeblnAvailable(hasWebLnProvider());
  }, []);

  function stopPolling() {
    if (pollingRef.current) {
      clearInterval(pollingRef.current);
      pollingRef.current = null;
    }
  }

  async function runWebLnPayment(paymentRequest: string) {
    if (!hasWebLnProvider()) {
      setWeblnAvailable(false);
      setWeblnState("unavailable");
      setWeblnNotice(
        "No WebLN wallet detected. Scan the QR code or copy the payment request below.",
      );
      return;
    }

    setWeblnAvailable(true);
    setWeblnState("paying");
    setWeblnNotice("Requesting payment in your WebLN wallet...");

    const result = await attemptWebLnPayment(paymentRequest);
    if (result.ok) {
      setWeblnState("sent");
      setWeblnNotice("Payment submitted via WebLN. Waiting for network confirmation...");
      return;
    }

    setWeblnState(result.reason === "unavailable" ? "unavailable" : "fallback");
    setWeblnNotice(result.message);
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError("");
    setWeblnNotice("");
    setWeblnState("idle");
    setCopied(false);
    setCopyMessage("");
    setStatus("creating");

    try {
      const nextInvoice = await createInvoice(formId, {
        sender_name: senderName,
        sender_email: senderEmail,
        body: message,
      });

      const nextQr = await QRCode.toDataURL(nextInvoice.payment_request, {
        margin: 2,
        width: 300,
        errorCorrectionLevel: "M",
        color: {
          dark: "#000000",
          light: "#ffffff",
        },
      });

      setInvoice(nextInvoice);
      setQrDataUrl(nextQr);
      setStatus("pending");
      startPolling(nextInvoice.invoice_id);
      await runWebLnPayment(nextInvoice.payment_request);
    } catch (submitError) {
      setStatus("failed");
      setError(submitError instanceof Error ? submitError.message : "Could not create invoice");
    }
  }

  function startPolling(invoiceId: string) {
    stopPolling();

    pollingRef.current = setInterval(async () => {
      try {
        const invoiceStatus = await checkInvoice(invoiceId);

        if (invoiceStatus.status === "paid" || invoiceStatus.paid_at !== null) {
          setStatus("paid");
          stopPolling();
        } else if (invoiceStatus.status === "failed" || invoiceStatus.status === "expired") {
          setStatus("failed");
          setError("This invoice expired before payment was confirmed. Please try again.");
          stopPolling();
        }
      } catch (pollingError) {
        console.error("Polling error", pollingError);
      }
    }, 2000);
  }

  async function handleSimulatePayment() {
    if (!invoice) return;

    setError("");

    try {
      const response = await fetch(
        `${API_URL}/invoices/${encodeURIComponent(invoice.invoice_id)}/mock-pay`,
        { method: "POST" },
      );

      if (!response.ok) {
        const body = await response.json().catch(() => null);
        throw new Error(body?.error || "Failed to simulate payment");
      }

      const result = await response.json();

      if (result.status === "paid" || result.paid_at) {
        setStatus("paid");
        stopPolling();
      }
    } catch (paymentError) {
      setError(paymentError instanceof Error ? paymentError.message : "Failed to simulate payment");
    }
  }

  useEffect(() => {
    return () => {
      stopPolling();
    };
  }, []);

  function resetToForm(preserveMessage = false) {
    stopPolling();
    setInvoice(null);
    setQrDataUrl("");
    setError("");
    setCopied(false);
    setCopyMessage("");
    setWeblnNotice("");
    setWeblnState("idle");
    setStatus("idle");
    if (!preserveMessage) {
      setSenderName("");
      setSenderEmail("");
      setMessage("");
    }
  }

  const copyToClipboard = async () => {
    if (!invoice) return;

    try {
      if (navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(invoice.payment_request);
      } else {
        const input = document.getElementById(invoiceInputId) as HTMLInputElement | null;
        if (!input) {
          throw new Error("Clipboard unavailable");
        }
        input.select();
        document.execCommand("copy");
      }
      setCopied(true);
      setCopyMessage("Lightning payment request copied to clipboard.");
      setTimeout(() => {
        setCopied(false);
        setCopyMessage("");
      }, 2500);
    } catch {
      setCopyMessage("Could not copy automatically. Select the invoice text and copy manually.");
    }
  };

  if (status === "paid") {
    return (
      <div
        className="flex flex-col items-center justify-center p-10 text-center space-y-4 bg-white min-h-[400px]"
        role="status"
        aria-live="polite"
      >
        <div className="w-16 h-16 bg-green-50 rounded-full flex items-center justify-center">
          <CheckCircle className="w-10 h-10 text-satGreen" aria-hidden="true" />
        </div>
        <h2 className="text-2xl font-bold text-satBlack brand-font">Message Sent!</h2>
        <p className="text-slate-600 max-w-[260px]">
          Your payment is confirmed and your message has been sent.
        </p>
        <button
          type="button"
          onClick={() => resetToForm(false)}
          className="text-satBlue font-semibold hover:underline mt-4 rounded px-2 py-1 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
        >
          Send another message
        </button>
      </div>
    );
  }

  const showForm = status === "idle" || status === "creating" || !invoice;

  return (
    <div className="max-w-md mx-auto bg-white border border-slate-200 rounded-xl overflow-hidden font-body">
      <div className="p-6 space-y-5">
        <div className="flex items-center justify-between">
          <h1 className="text-lg font-bold text-satBlack brand-font">SatGo</h1>
          <StatusBadge status={status} />
        </div>

        {showForm ? (
          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor={nameId} className="block text-sm font-bold text-satBlack">
                Your name
              </label>
              <input
                id={nameId}
                name="sender_name"
                type="text"
                autoComplete="name"
                required
                value={senderName}
                onChange={(event) => setSenderName(event.target.value)}
                placeholder="Your name"
                className="w-full bg-white border border-slate-200 rounded-lg p-3 text-satBlack placeholder:text-slate-400 focus:ring-2 focus:ring-satBlue/20 focus:border-satBlue outline-none transition-all shadow-sm"
              />
            </div>

            <div className="space-y-1.5">
              <label htmlFor={emailId} className="block text-sm font-bold text-satBlack">
                Your email
              </label>
              <input
                id={emailId}
                name="sender_email"
                type="email"
                autoComplete="email"
                required
                value={senderEmail}
                onChange={(event) => setSenderEmail(event.target.value)}
                placeholder="you@example.com"
                className="w-full bg-white border border-slate-200 rounded-lg p-3 text-satBlack placeholder:text-slate-400 focus:ring-2 focus:ring-satBlue/20 focus:border-satBlue outline-none transition-all shadow-sm"
              />
            </div>

            <div className="space-y-1.5">
              <label htmlFor={messageId} className="block text-sm font-bold text-satBlack">
                Message
              </label>
              <textarea
                id={messageId}
                name="body"
                required
                minLength={10}
                aria-describedby={messageHintId}
                value={message}
                onChange={(event) => setMessage(event.target.value)}
                placeholder="What's on your mind?"
                className="w-full h-28 bg-white border border-slate-200 rounded-lg p-3 text-satBlack placeholder:text-slate-400 focus:ring-2 focus:ring-satBlue/20 focus:border-satBlue outline-none transition-all resize-none shadow-sm"
              />
              <p id={messageHintId} className="text-xs text-slate-600">
                Your message must contain at least 10 characters.
              </p>
            </div>

            <div className="flex items-center justify-between p-4 bg-slate-50 rounded-lg border border-slate-100">
              <span className="text-sm font-semibold text-slate-600">Amount</span>
              <span className="font-bold text-satBlue">Set by form owner</span>
            </div>

            <PrimaryButton
              type="submit"
              disabled={status === "creating"}
              className="w-full shadow-sm"
            >
              {status === "creating" ? (
                <>
                  <Loader2 className="w-4 h-4 motion-safe:animate-spin" aria-hidden="true" />
                  Generating Invoice...
                </>
              ) : (
                <>
                  <Send className="w-4 h-4" aria-hidden="true" />
                  Pay &amp; Submit
                </>
              )}
            </PrimaryButton>
          </form>
        ) : (
          <div className="space-y-5">
            <div className="flex flex-col items-center space-y-4">
              <div className="text-center">
                <p className="text-sm font-semibold text-slate-600">Amount due</p>
                <p className="text-2xl font-bold text-satBlue">{invoice.amount_sats} SATS</p>
              </div>

              {weblnNotice && (
                <div
                  role="status"
                  aria-live="polite"
                  className={`w-full rounded-lg border p-3 text-xs font-medium ${
                    weblnState === "sent"
                      ? "border-green-200 bg-green-50 text-satGreen"
                      : weblnState === "paying"
                        ? "border-blue-200 bg-blue-50 text-satBlue"
                        : "border-amber-200 bg-amber-50 text-amber-900"
                  }`}
                >
                  {weblnNotice}
                </div>
              )}

              {qrDataUrl && (
                <div className="p-3 bg-white border border-slate-200 rounded-xl shadow-sm text-center">
                  <img
                    src={qrDataUrl}
                    alt={`Lightning invoice QR code for ${invoice.amount_sats} sats`}
                    className="w-40 h-40 mx-auto"
                  />
                  <p className="mt-2 text-xs text-slate-600">
                    Scan with any mobile Lightning wallet
                  </p>
                </div>
              )}

              <div className="w-full space-y-3">
                <div>
                  <label htmlFor={invoiceInputId} className="sr-only">
                    Lightning payment request
                  </label>
                  <div className="flex items-stretch gap-2">
                    <input
                      id={invoiceInputId}
                      type="text"
                      readOnly
                      value={invoice.payment_request}
                      onFocus={(event) => event.currentTarget.select()}
                      className="min-w-0 flex-1 rounded-lg border border-slate-200 bg-slate-50 px-3 py-2.5 text-xs font-mono text-slate-700 focus:border-satBlue focus:outline-none focus:ring-2 focus:ring-satBlue/20"
                    />
                    <button
                      type="button"
                      onClick={copyToClipboard}
                      aria-label={
                        copied ? "Payment request copied" : "Copy Lightning payment request"
                      }
                      className="inline-flex shrink-0 items-center justify-center gap-1.5 rounded-lg border border-slate-200 bg-white px-3 py-2 text-xs font-bold text-satBlack transition hover:bg-slate-50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
                    >
                      {copied ? (
                        <>
                          <CheckCircle className="w-4 h-4 text-satGreen" aria-hidden="true" />
                          <span>Copied</span>
                        </>
                      ) : (
                        <>
                          <Copy className="w-4 h-4 text-slate-600" aria-hidden="true" />
                          <span>Copy</span>
                        </>
                      )}
                    </button>
                  </div>
                  {copyMessage && (
                    <p role="status" aria-live="polite" className="mt-1.5 text-xs text-satGreen">
                      {copyMessage}
                    </p>
                  )}
                </div>

                <div className={`grid gap-3 ${weblnAvailable ? "grid-cols-2" : "grid-cols-1"}`}>
                  {weblnAvailable && (
                    <button
                      type="button"
                      disabled={weblnState === "paying"}
                      onClick={() => runWebLnPayment(invoice.payment_request)}
                      className="flex items-center justify-center gap-2 p-3 bg-satBlue hover:bg-blue-700 disabled:opacity-60 text-white rounded-lg text-sm font-bold transition-colors shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
                    >
                      {weblnState === "paying" ? (
                        <Loader2 className="w-4 h-4 motion-safe:animate-spin" aria-hidden="true" />
                      ) : (
                        <Wallet className="w-4 h-4" aria-hidden="true" />
                      )}
                      {weblnState === "paying" ? "Opening Wallet..." : "Pay with WebLN"}
                    </button>
                  )}
                  <a
                    href={`lightning:${invoice.payment_request}`}
                    className="flex items-center justify-center gap-2 p-3 bg-white hover:bg-slate-50 text-satBlack border border-slate-200 rounded-lg text-sm font-bold transition-colors shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
                  >
                    <ExternalLink className="w-4 h-4" aria-hidden="true" />
                    Open Wallet
                  </a>
                </div>

                {isMock && (
                  <button
                    type="button"
                    onClick={handleSimulatePayment}
                    className="w-full flex items-center justify-center gap-2 p-2.5 text-xs font-bold text-amber-800 bg-amber-50 hover:bg-amber-100 border border-amber-200 rounded-lg transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
                  >
                    <CreditCard className="w-3.5 h-3.5" aria-hidden="true" />
                    Simulate Demo Payment
                  </button>
                )}
              </div>
            </div>

            {status === "pending" && (
              <div
                role="status"
                aria-live="polite"
                className="p-3.5 bg-satBlue/5 border border-satBlue/15 rounded-lg"
              >
                <p className="text-xs text-slate-700 leading-relaxed text-center">
                  Waiting for Lightning payment confirmation...
                </p>
              </div>
            )}

            <button
              type="button"
              onClick={() => resetToForm(true)}
              className="inline-flex w-full items-center justify-center gap-1.5 rounded-lg py-1.5 text-xs font-semibold text-slate-600 hover:text-satBlack focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-satBlue focus-visible:ring-offset-2"
            >
              <ArrowLeft className="w-3.5 h-3.5" aria-hidden="true" />
              {status === "failed" ? "Back to form and try again" : "Edit message"}
            </button>
          </div>
        )}

        {error && (
          <div
            role="alert"
            className="flex items-start space-x-2 p-3 bg-red-50 border border-red-200 rounded-lg text-satRed text-xs font-semibold"
          >
            <AlertTriangle className="w-4 h-4 shrink-0" aria-hidden="true" />
            <p>{error}</p>
          </div>
        )}
      </div>
    </div>
  );
}
