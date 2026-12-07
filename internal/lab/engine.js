import http from 'k6/http';
import { Counter } from 'k6/metrics';
import exec from 'k6/execution';

const config = JSON.parse(open('./config.json'));
const captureFailures = new Counter('loadtrace_capture_failures');
export const options = {
  scenarios: { journey: config.schedule },
  maxRedirects: 0,
  discardResponseBodies: true,
  systemTags: ['status', 'name'],
  noCookiesReset: false,
};

function interpolate(value, variables, encode = String) {
  return value.replace(/\{\{([A-Za-z][A-Za-z0-9_]{0,39})\}\}/g, (_, key) => {
    if (!Object.hasOwn(variables, key)) throw new Error('Undefined scenario variable');
    return encode(variables[key]);
  });
}

export default function () {
  const variables = Object.assign(Object.create(null), config.variables, {
    iteration: exec.scenario.iterationInTest,
    seed: config.seed,
  });
  for (const [index, step] of config.steps.entries()) {
    const url = config.origin + interpolate(step.path, variables, encodeURIComponent);
    const query = Object.entries(step.query || {}).map(([key, value]) =>
      encodeURIComponent(key) + '=' + encodeURIComponent(interpolate(value, variables))
    );
    const headers = {};
    for (const [key, value] of Object.entries(step.headers || {})) headers[key] = interpolate(value, variables);
    if (__ENV.LOADTRACE_BEARER) headers.Authorization = 'Bearer ' + __ENV.LOADTRACE_BEARER;
    const capturing = Object.keys(step.capture || {}).length > 0;
    const body = step.body ? interpolate(step.body, variables, (value) => {
      if (headers['Content-Type']?.includes('json') || headers['content-type']?.includes('json')) {
        return JSON.stringify(String(value)).slice(1, -1);
      }
      return String(value);
    }) : null;
    const response = http.request(step.method, url + (query.length ? '?' + query.join('&') : ''), body, {
      headers,
      redirects: 0,
      timeout: '3s',
      responseType: capturing ? 'text' : 'none',
      tags: { name: 'step-' + (index + 1) },
    });
    if (capturing) {
      try {
        if (response.status < 200 || response.status >= 300) throw new Error('Unsuccessful response');
        const document = response.json();
        for (const [name, selector] of Object.entries(step.capture)) {
          const value = selector.split('.').reduce((value, part) => {
            if (value === null || typeof value !== 'object' || !Object.hasOwn(value, part)) return undefined;
            return value[part];
          }, document);
          if (!['string', 'number', 'boolean'].includes(typeof value) || String(value).length > 512) {
            throw new Error('Missing or oversized response field');
          }
          variables[name] = value;
        }
      } catch {
        captureFailures.add(1);
        return;
      }
    }
  }
}
