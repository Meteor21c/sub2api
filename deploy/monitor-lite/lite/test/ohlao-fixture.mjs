// Preloaded only in a test child. No network calls or real API credentials.
import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import https from "node:https";
import { Readable } from "node:stream";

let requests = 0;
https.request = (url, options, onResponse) => {
  const req = new EventEmitter();
  req.setTimeout = () => req;
  req.end = () => queueMicrotask(() => {
    assert.equal(++requests, 1);
    assert.equal(url.href, "https://api.ohlaoai.com/v1/usage?days=7&timezone=Asia%2FShanghai");
    assert.equal(options.method, "GET");
    assert.equal(options.headers.Authorization, "Bearer fixture-upstream-key");
    const response = Readable.from([Buffer.from(process.env.FIXTURE_WALLET)]);
    response.statusCode = 200;
    onResponse(response);
  });
  return req;
};
