const { parseOrderTotal } = require('./src/orders');

function main(text) {
  return parseOrderTotal(text);
}

try {
  main('{"items": null}');
} catch (error) {
  print(error.stack);
}
