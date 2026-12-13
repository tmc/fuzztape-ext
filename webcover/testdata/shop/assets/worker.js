onmessage = event => {
  postMessage(event.data + 1);
};
postMessage(0);
