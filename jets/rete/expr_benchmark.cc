#include <vector>

#include <benchmark/benchmark.h>
#include "boost/variant.hpp"

#include "../rdf/rdf_types.h"
#include "../rete/rete_types.h"
#include "../rete/rete_types_impl.h"

using namespace jets::rdf;
using namespace jets::rete;

// Three terms joined by `or`, right-nested: t0 or (t1 or t2). The third is true:
// ("Hello " + (1 + 2)) regex "(\\d)" is "3". The operands of regex were the other
// way round until 2026-12-13, so every term was null and each run printed ERROR.
static void BM_expr(benchmark::State& state) {
  std::vector<ExprBasePtr> data;
  data.push_back(
    create_expr_binary_operator<EqVisitor>(0, 
      create_expr_binary_operator<RegexVisitor>(0, 
        create_expr_binary_operator<AddVisitor>(0, 
          create_expr_cst(RdfAstType(LString("Hello "))),
          create_expr_binary_operator<AddVisitor>(0, 
            create_expr_cst(RdfAstType(LInt32(1))), 
            create_expr_cst(RdfAstType(LUInt64(2)))
          )
        ),
        create_expr_cst(RdfAstType(LString("(\\d)")))
      ), 
      create_expr_cst(RdfAstType(LString("1")))
    )
  );
  data.push_back(
    create_expr_binary_operator<EqVisitor>(0, 
      create_expr_binary_operator<RegexVisitor>(0, 
        create_expr_binary_operator<AddVisitor>(0, 
          create_expr_cst(RdfAstType(LString("Hello "))),
          create_expr_binary_operator<AddVisitor>(0, 
            create_expr_cst(RdfAstType(LInt32(1))), 
            create_expr_cst(RdfAstType(LUInt64(2)))
          )
        ),
        create_expr_cst(RdfAstType(LString("(\\d)")))
      ), 
      create_expr_cst(RdfAstType(LString("2")))
  ));
  data.push_back(
    create_expr_binary_operator<EqVisitor>(0, 
      create_expr_binary_operator<RegexVisitor>(0, 
        create_expr_binary_operator<AddVisitor>(0, 
          create_expr_cst(RdfAstType(LString("Hello "))),
          create_expr_binary_operator<AddVisitor>(0, 
            create_expr_cst(RdfAstType(LInt32(1))), 
            create_expr_cst(RdfAstType(LUInt64(2)))
          )
        ),
        create_expr_cst(RdfAstType(LString("(\\d)")))
      ), 
      create_expr_cst(RdfAstType(LString("3")))
  ));
  auto expr = create_expr_binary_operator<OrVisitor>(0, data[0],
    create_expr_binary_operator<OrVisitor>(0, data[1], data[2]));

  for (auto _ : state) {
    if(not to_bool(expr->eval(nullptr, nullptr))) std::cout<<"ERROR!!!!"<<std::endl;
  }

}
// Register the function as a benchmark
BENCHMARK(BM_expr);

BENCHMARK_MAIN();