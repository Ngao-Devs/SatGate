import type { ButtonHTMLAttributes, ReactNode } from "react";

type PrimaryButtonProps = ButtonHTMLAttributes<HTMLButtonElement> & {
  children: ReactNode;
  tone?: "primary" | "success" | "neutral";
};

export function PrimaryButton({
  children,
  className = "",
  tone = "primary",
  type = "button",
  ...props
}: PrimaryButtonProps) {
  const toneClass =
    tone === "success"
      ? "bg-satGreen text-white hover:bg-green-700 focus-visible:ring-satGreen"
      : tone === "neutral"
        ? "bg-satBlack text-white hover:bg-black focus-visible:ring-satBlack"
        : "bg-satBlue text-white hover:bg-blue-700 focus-visible:ring-satBlue";

  return (
    <button
      type={type}
      className={`inline-flex h-11 items-center justify-center gap-2 rounded-md px-4 text-sm font-semibold transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-offset-2 disabled:opacity-60 ${toneClass} ${className}`}
      {...props}
    >
      {children}
    </button>
  );
}
