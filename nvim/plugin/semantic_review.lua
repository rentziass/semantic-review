if vim.g.loaded_semantic_review then
  return
end
vim.g.loaded_semantic_review = true
require("semantic_review").setup()
