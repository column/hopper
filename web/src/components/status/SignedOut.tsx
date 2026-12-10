// SignedOut fills the window when hopper up refuses it: the hopper app opened
// with no cookie, or a window from a run whose key is gone. The event stream
// keeps retrying, so the page comes back by itself once Chrome has the key.
export function SignedOut() {
  return (
    <main className="flex h-full items-center justify-center p-8">
      <div className="max-w-md space-y-3 text-[13px] leading-relaxed">
        <h1 className="text-[15px] font-medium text-blue-800 dark:text-white">hopper up does not know this window</h1>
        <p>
          Run <code className="font-mono text-[12px]">hopper up</code> to open hopper with its link. If this is the hopper app,
          or it still shows this, run <code className="font-mono text-[12px]">hopper up --no-window</code> and open the link it
          prints in Chrome.
        </p>
        <p className="text-muted-foreground">This window reconnects on its own once Chrome has the link&apos;s key.</p>
      </div>
    </main>
  );
}
