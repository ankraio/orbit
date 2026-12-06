import type { Metadata, Viewport } from "next";
import "./globals.css";
import "@xterm/xterm/css/xterm.css";
export const metadata: Metadata = {
  title: "Orbit by Ankra · Your AI workspace",
  description: "A conversation. A computer. A little more possible.",
};
export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  viewportFit: "cover",
};
export default function Layout({
  children,
}: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="en" data-theme="dark" suppressHydrationWarning>
      <head>
        <script
          dangerouslySetInnerHTML={{
            __html: `try{document.documentElement.dataset.theme=localStorage.getItem('orbit-theme')==='light'?'light':'dark'}catch{}`,
          }}
        />
      </head>
      <body>{children}</body>
    </html>
  );
}
