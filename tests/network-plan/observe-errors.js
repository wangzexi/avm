(() => {
  const errors = [];
  window.avmTestErrors = errors;
  const describe = value => value instanceof Error && value.stack
    ? String(value) + '\n' + value.stack : String(value);
  addEventListener('error', event => errors.push(describe(event.error || event.message)));
  addEventListener('unhandledrejection', event => errors.push(describe(event.reason)));
  const oldError = console.error;
  console.error = (...args) => {
    errors.push('console.error: ' + args.map(describe).join(' '));
    oldError.apply(console, args);
  };
})();
