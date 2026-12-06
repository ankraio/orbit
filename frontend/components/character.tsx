const kinds = new Set(["atlas", "scout", "sage"]);

function Visor() {
  return (
    <g className="visor">
      <rect x="14.5" y="19.5" width="19" height="9" rx="4.5" />
      <circle className="glint" cx="20" cy="24" r="1.7" />
      <circle className="glint" cx="28" cy="24" r="1.7" />
    </g>
  );
}

function Atlas() {
  return (
    <>
      <ellipse className="ring" cx="24" cy="25" rx="22" ry="6.5" transform="rotate(-16 24 25)" />
      <circle className="planet" cx="24" cy="24" r="14.5" />
      <Visor />
      <path className="ring" d="M2 25 A22 6.5 0 0 0 46 25" transform="rotate(-16 24 25)" />
    </>
  );
}

function Scout() {
  return (
    <>
      <circle className="orbit" cx="22" cy="26" r="19.5" />
      <circle className="planet" cx="22" cy="26" r="14.5" />
      <g transform="translate(-2 2)">
        <Visor />
      </g>
      <circle className="moon" cx="35.8" cy="12.2" r="4.5" />
    </>
  );
}

function Sage() {
  return (
    <>
      <circle className="planet" cx="23" cy="25" r="15.5" />
      <path className="shade" d="M23 9.5 A15.5 15.5 0 0 1 23 40.5 A11 15.5 0 0 0 23 9.5 Z" />
      <g transform="translate(-1 1)">
        <Visor />
      </g>
      <path className="spark" d="M40 3 L41.6 7.4 L46 9 L41.6 10.6 L40 15 L38.4 10.6 L34 9 L38.4 7.4 Z" />
    </>
  );
}

export function Character({
  kind = "atlas",
  large = false,
  mood = "happy",
}: {
  kind?: string;
  large?: boolean;
  mood?: string;
}) {
  const resolved = kinds.has(kind) ? kind : "atlas";
  return (
    <span
      aria-hidden="true"
      className={`character ${resolved} ${large ? "large" : ""} ${mood}`}
    >
      <svg viewBox="0 0 48 48" focusable="false">
        {resolved === "scout" ? <Scout /> : resolved === "sage" ? <Sage /> : <Atlas />}
      </svg>
    </span>
  );
}
