function sumPrices(items) {
  return items.reduce(function (total, item) {
    return total + item.price;
  }, 0);
}

function parseOrderTotal(text) {
  const order = JSON.parse(text);
  return sumPrices(order.items);
}

module.exports = { parseOrderTotal };
