"use client";
import { type RefObject, useEffect, useState } from "react";

/**
 * Full screen for one element. Where the browser does not offer the Fullscreen API for it (iPhone Safari allows only
 * video elements), the element covers the window instead through the cover-window class.
 */
export function useFullscreen(ref: RefObject<HTMLElement | null>) {
  const [native, setNative] = useState(false);
  const [cover, setCover] = useState(false);
  useEffect(() => {
    const change = () => setNative(document.fullscreenElement === ref.current);
    document.addEventListener("fullscreenchange", change);
    return () => document.removeEventListener("fullscreenchange", change);
  }, [ref]);
  // The phone keyboard shrinks only the visual viewport; a covering element follows it so its bottom row (the
  // extra-keys bar) stays above the keyboard.
  useEffect(() => {
    const element = ref.current;
    const viewport = window.visualViewport;
    if (!cover || !element || !viewport) return;
    const fit = () => {
      element.style.setProperty("--cover-top", `${viewport.offsetTop}px`);
      element.style.setProperty("--cover-height", `${viewport.height}px`);
    };
    fit();
    viewport.addEventListener("resize", fit);
    viewport.addEventListener("scroll", fit);
    return () => {
      viewport.removeEventListener("resize", fit);
      viewport.removeEventListener("scroll", fit);
      element.style.removeProperty("--cover-top");
      element.style.removeProperty("--cover-height");
    };
  }, [cover, ref]);
  useEffect(() => {
    if (!cover) return;
    const escape = (event: KeyboardEvent) => {
      if (event.key === "Escape" && event.target === document.body) setCover(false);
    };
    document.addEventListener("keydown", escape);
    return () => document.removeEventListener("keydown", escape);
  }, [cover]);
  const toggle = () => {
    if (document.fullscreenElement) void document.exitFullscreen();
    else if (cover) setCover(false);
    else if (document.fullscreenEnabled && ref.current?.requestFullscreen)
      void ref.current.requestFullscreen().catch(() => setCover(true));
    else setCover(true);
  };
  return { active: native || cover, cover, toggle, exit: () => setCover(false) };
}
