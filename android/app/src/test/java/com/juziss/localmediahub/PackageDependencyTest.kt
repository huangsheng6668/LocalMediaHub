package com.juziss.localmediahub

import java.io.File
import org.junit.Assert.assertTrue
import org.junit.Test

/** Check direct imports between the app's feature packages, excluding the
 * root application/activities where the navigation graph is composed. */
class PackageDependencyTest {
    @Test
    fun featurePackagesHaveAcyclicImports() {
        val sources = listOf(".", "app", "android/app")
            .map { File(it, "src/main/java/com/juziss/localmediahub") }
            .first { File(it, "data").isDirectory }
        val packages = sources.listFiles().orEmpty().filter { it.isDirectory }.associateBy { it.name }
        val pattern = Regex("""^import\s+com\.juziss\.localmediahub\.(\w+)\.""")
        val graph = packages.mapValues { (name, dir) ->
            dir.walkTopDown().filter { it.extension == "kt" }
                .flatMap { it.readLines().asSequence() }
                .mapNotNull { pattern.find(it.trim())?.groupValues?.get(1) }
                .filter { it != name && it in packages }
                .toSet()
        }
        assertTrue("No Kotlin feature imports found", graph.values.any { it.isNotEmpty() })
        val checked = mutableSetOf<String>()
        fun visit(name: String, path: List<String>) {
            if (name in checked) return
            val chain = path + name
            assertTrue("Package cycle " + chain.joinToString(" → "), name !in path)
            graph.getValue(name).forEach { visit(it, chain) }
            checked.add(name)
        }
        graph.keys.forEach { visit(it, emptyList()) }
    }
}
